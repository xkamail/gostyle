package main

import (
	"bytes"
	"go/ast"
	"go/constant"
	"go/parser"
	"go/token"
	"go/types"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/multichecker"
	"golang.org/x/tools/go/types/typeutil"
)

// pgctx is matched by package name, so acoshift/pgsql/pgctx and a repo's own copy both count.
const pgstmtPath = "github.com/acoshift/pgsql/pgstmt"

var (
	upperSQL  = regexp.MustCompile(`\b(SELECT|INSERT|UPDATE|DELETE|FROM|WHERE|JOIN|AND|OR|NOT|ORDER|GROUP|BY|HAVING|VALUES|SET|INTO|RETURNING|LIMIT|OFFSET|EXISTS|AS|ON|CONFLICT|DO|NOTHING|IN|IS|NULL|CASE|WHEN|THEN|ELSE|END|DISTINCT|COUNT|COALESCE|SUM)\b`)
	sqlQuoted = regexp.MustCompile(`'[^']*'|"[^"]*"`)
	sqlClause = regexp.MustCompile(`(?i)\b(select|insert|update|delete|where|set|values|returning|on\s+conflict|join|group\s+by|order\s+by|having|limit|offset|union)\b`)
	acronym   = regexp.MustCompile(`(^|[a-z0-9])(Id|Ids|Url|Urls|Uri|Api|Http|Json|Sql|Ip)([A-Z0-9]|$)`)
	codeToken = regexp.MustCompile(`[(){}]|:=|\breturn\b`)
	banner    = regexp.MustCompile(`^\s*[-=*#~/]{3,}`)
)

func runLint() {
	multichecker.Main(
		pgIter, sqlStyle, sqlArgs, sharedSQL, discardedErr, handlerErr, wrapErr, stdLog, ctxBackground,
		acronymName, moneyDecimal, validFirst, omitEmpty, slopComment, zeroDecl, exportFirst, testFile, testName, testCleanup, sqlComment, pkgAlias, kindSuffix, stutter, singleUse,
	)
}

func pgFunc(pass *analysis.Pass, call *ast.CallExpr) string {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil || fn.Pkg().Name() != "pgctx" || fn.Pkg() == pass.Pkg {
		return ""
	}
	return fn.Name()
}

// modulePath is the analyzed package's module, so the /api, /backoffice and /worker
// trees resolve in whichever repo gostyle runs in.
func modulePath(pass *analysis.Pass) string {
	if pass.Module == nil {
		return ""
	}
	return pass.Module.Path
}

func isTest(pass *analysis.Pass, n ast.Node) bool {
	return strings.HasSuffix(pass.Fset.File(n.Pos()).Name(), "_test.go")
}

func isHandlerPkg(pass *analysis.Pass) bool {
	p, module := pass.Pkg.Path(), modulePath(pass)
	for _, tree := range []string{"/api", "/apis", "/backoffice"} {
		if p == module+tree || strings.HasPrefix(p, module+tree+"/") {
			return true
		}
	}
	return false
}

func handlerSig(pass *analysis.Pass, fd *ast.FuncDecl) (paramName string, params *types.Named, result types.Type, ok bool) {
	if fd.Recv != nil || fd.Body == nil || !fd.Name.IsExported() {
		return "", nil, nil, false
	}
	sig, ok := pass.TypesInfo.Defs[fd.Name].Type().(*types.Signature)
	if !ok || sig.Params().Len() != 2 || sig.Results().Len() != 2 {
		return "", nil, nil, false
	}
	pt := sig.Params().At(1).Type()
	if ptr, ok := pt.(*types.Pointer); ok {
		pt = ptr.Elem()
	}
	named, ok := pt.(*types.Named)
	if !ok || !strings.HasSuffix(named.Obj().Name(), "Params") {
		return "", nil, nil, false
	}
	return sig.Params().At(1).Name(), named, sig.Results().At(0).Type(), true
}

var pgIter = &analysis.Analyzer{
	Name: "pgiter",
	Doc:  "use pgctx.Iter instead of pgctx.Query + rows.Next",
	Run: func(pass *analysis.Pass) (any, error) {
		for _, f := range pass.Files {
			ast.Inspect(f, func(n ast.Node) bool {
				if call, ok := n.(*ast.CallExpr); ok && pgFunc(pass, call) == "Query" {
					pass.Reportf(call.Pos(), "use pgctx.Iter instead of pgctx.Query + rows.Next")
				}
				return true
			})
		}
		return nil, nil
	},
}

var sqlStyle = &analysis.Analyzer{
	Name: "sqlstyle",
	Doc:  "SQL passed to pgctx must be a lowercase backtick string, multi-line when it has more than 2 clauses",
	Run: func(pass *analysis.Pass) (any, error) {
		for _, f := range pass.Files {
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				idx := 1
				switch pgFunc(pass, call) {
				case "Exec", "QueryRow", "Query":
				case "Iter":
					idx = 2
				default:
					return true
				}
				if len(call.Args) <= idx {
					return true
				}
				lit, ok := call.Args[idx].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				if lit.Value[0] == '"' {
					pass.Reportf(lit.Pos(), "SQL must be a backtick string, not double-quoted")
				}
				if m := upperSQL.FindString(sqlQuoted.ReplaceAllString(lit.Value, "")); m != "" {
					pass.Reportf(lit.Pos(), "SQL keywords must be lowercase (found %q)", m)
				}
				if !strings.Contains(lit.Value, "\n") && len(sqlClause.FindAllString(sqlQuoted.ReplaceAllString(lit.Value, ""), -1)) > 2 {
					pass.Reportf(lit.Pos(), "SQL with more than 2 clauses must be multi-line, 1 clause per line")
				}
				return true
			})
		}
		return nil, nil
	},
}

var sqlArgs = &analysis.Analyzer{
	Name: "sqlargs",
	Doc:  "args after a multi-line SQL string or wrapped after a one-line SQL string, and its Scan args, go one per line with ) on its own line",
	Run: func(pass *analysis.Pass) (any, error) {
		line := func(p token.Pos) int { return pass.Fset.Position(p).Line }
		multiLineSQL := func(call *ast.CallExpr, idx int) bool {
			if len(call.Args) <= idx {
				return false
			}
			lit, ok := call.Args[idx].(*ast.BasicLit)
			return ok && lit.Kind == token.STRING && line(lit.Pos()) != line(lit.End())
		}
		onePerLine := func(open token.Pos, args []ast.Expr, closing token.Pos, what string) {
			prev := line(open)
			for _, a := range args {
				if line(a.Pos()) <= prev {
					pass.Reportf(a.Pos(), "put each %s on its own line", what)
					return
				}
				prev = line(a.End())
			}
			if line(closing) <= prev {
				pass.Reportf(closing, "put ) after the last %s on its own line", what)
			}
		}
		for _, f := range pass.Files {
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Scan" && len(call.Args) > 0 {
					if inner, ok := sel.X.(*ast.CallExpr); ok && pgFunc(pass, inner) == "QueryRow" &&
						(len(call.Args) > 1 || multiLineSQL(inner, 1)) {
						onePerLine(call.Lparen, call.Args, call.Rparen, "Scan arg")
					}
				}
				idx := 1
				switch pgFunc(pass, call) {
				case "Exec", "QueryRow", "Query":
				case "Iter":
					idx = 2
				default:
					return true
				}
				if len(call.Args) <= idx+1 {
					return true
				}
				if !multiLineSQL(call, idx) && line(call.Args[idx+1].Pos()) == line(call.Args[idx].End()) {
					return true
				}
				onePerLine(call.Args[idx].End(), call.Args[idx+1:], call.Rparen, "query arg")
				return true
			})
		}
		return nil, nil
	},
}

var sharedSQL = &analysis.Analyzer{
	Name: "sharedsql",
	Doc:  "SQL, a whole query or a column fragment, is written inline at each pgctx/pgstmt call, never shared through a const or var",
	Run: func(pass *analysis.Pass) (any, error) {
		decls := map[types.Object]bool{}
		for _, f := range pass.Files {
			ast.Inspect(f, func(n ast.Node) bool {
				var names []*ast.Ident
				var values []ast.Expr
				switch n := n.(type) {
				case *ast.ValueSpec:
					names, values = n.Names, n.Values
				case *ast.AssignStmt:
					if n.Tok == token.DEFINE {
						for _, l := range n.Lhs {
							id, _ := l.(*ast.Ident)
							names = append(names, id)
						}
						values = n.Rhs
					}
				}
				if len(names) != len(values) {
					return true
				}
				for i, id := range names {
					if lit, ok := values[i].(*ast.BasicLit); ok && id != nil && lit.Kind == token.STRING {
						if obj := pass.TypesInfo.Defs[id]; obj != nil {
							decls[obj] = true
						}
					}
				}
				return true
			})
		}

		uses, sqlUses := map[types.Object]int{}, map[types.Object]int{}
		for _, obj := range pass.TypesInfo.Uses {
			if decls[obj] {
				uses[obj]++
			}
		}
		for _, f := range pass.Files {
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				for _, a := range sqlPositions(pass, call) {
					if id, ok := ast.Unparen(a).(*ast.Ident); ok && decls[pass.TypesInfo.Uses[id]] {
						sqlUses[pass.TypesInfo.Uses[id]]++
					}
				}
				return true
			})
		}

		for obj, n := range sqlUses {
			if n != uses[obj] {
				continue
			}
			if n == 1 {
				pass.Reportf(obj.Pos(), "%s holds SQL for 1 call; write the SQL inline at the call", obj.Name())
			} else {
				pass.Reportf(obj.Pos(), "%s shares SQL across %d calls; write the SQL inline at each call", obj.Name(), n)
			}
		}
		return nil, nil
	},
}

// sqlPositions returns the args of call that pgctx or pgstmt read as SQL text,
// not as query values.
func sqlPositions(pass *analysis.Pass, call *ast.CallExpr) []ast.Expr {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Pkg() == nil {
		return nil
	}
	switch {
	case fn.Pkg().Name() == "pgctx":
		idx := 1
		switch fn.Name() {
		case "Exec", "QueryRow", "Query":
		case "Iter":
			idx = 2
		default:
			return nil
		}
		if len(call.Args) <= idx {
			return nil
		}
		return call.Args[idx : idx+1]
	case fn.Pkg().Path() == pgstmtPath:
		params := fn.Type().(*types.Signature).Params()
		var out []ast.Expr
		for i, a := range call.Args {
			// a variadic call passes every extra arg to the last param
			switch params.At(min(i, params.Len()-1)).Name() {
			case "value", "values", "args":
			default:
				out = append(out, a)
			}
		}
		return out
	}
	return nil
}

var discardedErr = &analysis.Analyzer{
	Name: "discardederr",
	Doc:  "errors from pgctx and json.Unmarshal must be handled",
	Run: func(pass *analysis.Pass) (any, error) {
		mustCheck := func(e ast.Expr) bool {
			call, ok := e.(*ast.CallExpr)
			if !ok {
				return false
			}
			if pgFunc(pass, call) != "" {
				errType := types.Universe.Lookup("error").Type()
				t := pass.TypesInfo.TypeOf(call)
				if tup, ok := t.(*types.Tuple); ok {
					for v := range tup.Variables() {
						if types.Identical(v.Type(), errType) {
							return true
						}
					}
					return false
				}
				return t != nil && types.Identical(t, errType)
			}
			if fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func); ok && fn.Pkg() != nil &&
				fn.Pkg().Path() == "encoding/json" && fn.Name() == "Unmarshal" {
				return true
			}
			if sel, ok := call.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Scan" {
				if inner, ok := sel.X.(*ast.CallExpr); ok && pgFunc(pass, inner) == "QueryRow" {
					return true
				}
			}
			return false
		}
		for _, f := range pass.Files {
			ast.Inspect(f, func(n ast.Node) bool {
				switch s := n.(type) {
				case *ast.ExprStmt:
					if mustCheck(s.X) {
						pass.Reportf(s.Pos(), "error is ignored; handle it")
					}
				case *ast.AssignStmt:
					for _, l := range s.Lhs {
						if id, ok := l.(*ast.Ident); !ok || id.Name != "_" {
							return true
						}
					}
					if len(s.Rhs) == 1 && mustCheck(s.Rhs[0]) {
						pass.Reportf(s.Pos(), "error is discarded with _; handle it")
					}
				}
				return true
			})
		}
		return nil, nil
	},
}

var handlerErr = &analysis.Analyzer{
	Name: "handlererr",
	Doc:  "client-facing handler errors must use arpc.NewError / arpc.NewErrorCode",
	Run: func(pass *analysis.Pass) (any, error) {
		if !isHandlerPkg(pass) {
			return nil, nil
		}
		for _, f := range pass.Files {
			if isTest(pass, f) {
				continue
			}
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Body == nil || !fd.Name.IsExported() || fd.Type.Results == nil {
					continue
				}
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					if _, ok := n.(*ast.FuncLit); ok {
						return false
					}
					ret, ok := n.(*ast.ReturnStmt)
					if !ok || len(ret.Results) == 0 {
						return true
					}
					call, ok := ret.Results[len(ret.Results)-1].(*ast.CallExpr)
					if !ok || len(call.Args) == 0 {
						return true
					}
					fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
					if !ok || fn.Pkg() == nil {
						return true
					}
					name := fn.Pkg().Path() + "." + fn.Name()
					if name != "errors.New" && name != "fmt.Errorf" {
						return true
					}
					if lit, ok := call.Args[0].(*ast.BasicLit); ok && !strings.Contains(lit.Value, "%w") {
						pass.Reportf(call.Pos(), "%s reaches the client as \"internal error\"; use arpc.NewError / arpc.NewErrorCode", name)
					}
					return true
				})
			}
		}
		return nil, nil
	},
}

var wrapErr = &analysis.Analyzer{
	Name: "wraperr",
	Doc:  "arpc handlers return err directly, not wrapped with fmt.Errorf",
	Run: func(pass *analysis.Pass) (any, error) {
		if !isHandlerPkg(pass) {
			return nil, nil
		}
		for _, f := range pass.Files {
			if isTest(pass, f) {
				continue
			}
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				if _, _, _, ok := handlerSig(pass, fd); !ok {
					continue
				}
				ast.Inspect(fd.Body, func(n ast.Node) bool {
					ret, ok := n.(*ast.ReturnStmt)
					if !ok || len(ret.Results) == 0 {
						return true
					}
					call, ok := ret.Results[len(ret.Results)-1].(*ast.CallExpr)
					if !ok || len(call.Args) == 0 {
						return true
					}
					fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
					if !ok || fn.FullName() != "fmt.Errorf" {
						return true
					}
					if lit, ok := call.Args[0].(*ast.BasicLit); ok && strings.Contains(lit.Value, "%w") {
						pass.Reportf(call.Pos(), "no need to wrap with fmt.Errorf in a handler; return err directly")
					}
					return true
				})
			}
		}
		return nil, nil
	},
}

var stdLog = &analysis.Analyzer{
	Name: "stdlog",
	Doc:  "use log/slog, not the standard log package",
	Run: func(pass *analysis.Pass) (any, error) {
		for _, f := range pass.Files {
			for _, imp := range f.Imports {
				if imp.Path.Value == `"log"` && !isTest(pass, f) {
					pass.Reportf(imp.Pos(), "use log/slog instead of log")
				}
			}
		}
		return nil, nil
	},
}

var ctxBackground = &analysis.Analyzer{
	Name: "ctxbackground",
	Doc:  "handlers and workers must derive context from the request/task (pgctx lives on it)",
	Run: func(pass *analysis.Pass) (any, error) {
		if !isHandlerPkg(pass) && pass.Pkg.Path() != modulePath(pass)+"/worker" {
			return nil, nil
		}
		for _, f := range pass.Files {
			if isTest(pass, f) {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok {
					return true
				}
				if fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func); ok && fn.Pkg() != nil &&
					fn.Pkg().Path() == "context" && (fn.Name() == "Background" || fn.Name() == "TODO") {
					pass.Reportf(call.Pos(), "context.%s drops the request context (and its DB); use context.WithoutCancel(ctx)", fn.Name())
				}
				return true
			})
		}
		return nil, nil
	},
}

var acronymName = &analysis.Analyzer{
	Name: "acronym",
	Doc:  "acronyms in identifiers are all caps: ID, URL, API, HTTP, JSON, SQL, IP",
	Run: func(pass *analysis.Pass) (any, error) {
		for id, obj := range pass.TypesInfo.Defs {
			if obj == nil || id.Name == "_" {
				continue
			}
			if m := acronym.FindStringSubmatch(id.Name); m != nil {
				pass.Reportf(id.Pos(), "%s: write %q as %q", id.Name, m[2], strings.ToUpper(m[2]))
			}
		}
		return nil, nil
	},
}

var (
	moneyWords     = "price,amount,balance,quantity,fee"
	moneyExtra     string
	authorizeFirst string
)

func init() {
	moneyDecimal.Flags.StringVar(&moneyWords, "words", moneyWords, "comma-separated name stems that hold money")
	moneyDecimal.Flags.StringVar(&moneyExtra, "extra", "", "comma-separated stems added to -words")
	validFirst.Flags.StringVar(&authorizeFirst, "authfirst", "", "handler tree (e.g. backoffice) where an authorize* call may precede Valid()")
}

// moneyRegexp matches a name whose word starts with one of the stems, in camelCase
// or snake_case, so "totalAmount" and "fee_total" match but "management" does not.
func moneyRegexp(words string) *regexp.Regexp {
	var lower, upper []string
	for w := range strings.SplitSeq(words, ",") {
		if w = strings.ToLower(strings.TrimSpace(w)); w != "" {
			lower = append(lower, regexp.QuoteMeta(w))
			upper = append(upper, regexp.QuoteMeta(strings.ToUpper(w[:1])+w[1:]))
		}
	}
	return regexp.MustCompile(`(^(` + strings.Join(lower, "|") + `)|(` + strings.Join(upper, "|") + `))s?([A-Z0-9_]|$)`)
}

var moneyDecimal = &analysis.Analyzer{
	Name: "moneydecimal",
	Doc:  "money fields and params (names from -words/-extra) are decimal.Decimal, never float",
	Run: func(pass *analysis.Pass) (any, error) {
		moneyName := moneyRegexp(moneyWords + "," + moneyExtra)
		for id, obj := range pass.TypesInfo.Defs {
			v, ok := obj.(*types.Var)
			if !ok || v.Kind() == types.LocalVar || v.Kind() == types.RecvVar ||
				isTest(pass, id) || !moneyName.MatchString(id.Name) {
				continue
			}
			t := v.Type()
			if ptr, ok := t.(*types.Pointer); ok {
				t = ptr.Elem()
			}
			if b, ok := t.Underlying().(*types.Basic); ok && b.Info()&types.IsFloat != 0 {
				pass.Reportf(id.Pos(), "%s is %s; use decimal.Decimal (github.com/shopspring/decimal)", id.Name, v.Type())
			}
		}
		return nil, nil
	},
}

var validFirst = &analysis.Analyzer{
	Name: "validfirst",
	Doc:  "handlers validate params first: if err := p.Valid(); err != nil (after an authorize* call in the -authfirst tree)",
	Run: func(pass *analysis.Pass) (any, error) {
		if !isHandlerPkg(pass) {
			return nil, nil
		}
		authTree := authorizeFirst != "" && strings.HasPrefix(pass.Pkg.Path()+"/", modulePath(pass)+"/"+authorizeFirst+"/")
		initCall := func(s ast.Stmt) *ast.CallExpr {
			ifs, ok := s.(*ast.IfStmt)
			if !ok {
				return nil
			}
			as, ok := ifs.Init.(*ast.AssignStmt)
			if !ok || len(as.Rhs) != 1 {
				return nil
			}
			call, _ := as.Rhs[0].(*ast.CallExpr)
			return call
		}
		for _, f := range pass.Files {
			if isTest(pass, f) {
				continue
			}
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok {
					continue
				}
				p, params, _, ok := handlerSig(pass, fd)
				if !ok || p == "" || p == "_" || len(fd.Body.List) == 0 {
					continue
				}
				if m, _, _ := types.LookupFieldOrMethod(types.NewPointer(params), true, params.Obj().Pkg(), "Valid"); m == nil {
					continue
				}
				stmts := fd.Body.List
				_, onlyReturn := stmts[0].(*ast.ReturnStmt)
				if delegatesToCallee := onlyReturn && len(stmts) == 1; delegatesToCallee {
					continue
				}
				isNilDefault := func(s ast.Stmt) bool {
					ifs, ok := s.(*ast.IfStmt)
					if !ok || ifs.Init != nil {
						return false
					}
					be, ok := ifs.Cond.(*ast.BinaryExpr)
					if !ok || be.Op != token.EQL {
						return false
					}
					x, ok := be.X.(*ast.Ident)
					return ok && x.Name == p
				}
				isAuthorizeCall := func(s ast.Stmt) bool {
					c := initCall(s)
					if !authTree || c == nil {
						return false
					}
					fn, ok := typeutil.Callee(pass.TypesInfo, c).(*types.Func)
					return ok && strings.HasPrefix(strings.ToLower(fn.Name()), "authorize")
				}
				for len(stmts) > 0 && (isNilDefault(stmts[0]) || isAuthorizeCall(stmts[0])) {
					stmts = stmts[1:]
				}
				if len(stmts) > 0 {
					if c := initCall(stmts[0]); c != nil {
						if sel, ok := c.Fun.(*ast.SelectorExpr); ok && sel.Sel.Name == "Valid" {
							if x, ok := sel.X.(*ast.Ident); ok && x.Name == p {
								continue
							}
						}
					}
				}
				where := "first statement"
				if authTree {
					where = "first statement after the authorize call"
				}
				pass.Reportf(fd.Name.Pos(), "%s: %s must be `if err := %s.Valid(); err != nil { return nil, err }`", fd.Name.Name, where, p)
			}
		}
		return nil, nil
	},
}

var omitEmpty = &analysis.Analyzer{
	Name: "omitempty",
	Doc:  "handler Params/Result types return every field: no omitempty/omitzero in json tags",
	Run: func(pass *analysis.Pass) (any, error) {
		if !isHandlerPkg(pass) {
			return nil, nil
		}
		seen := map[*types.Named]bool{}
		var walk func(t types.Type)
		walk = func(t types.Type) {
			switch t := t.(type) {
			case *types.Pointer:
				walk(t.Elem())
			case *types.Slice:
				walk(t.Elem())
			case *types.Array:
				walk(t.Elem())
			case *types.Map:
				walk(t.Elem())
			case *types.Named:
				reportedInOwnPkg := t.Obj().Pkg() != pass.Pkg
				if reportedInOwnPkg || seen[t.Origin()] {
					return
				}
				seen[t.Origin()] = true
				walk(t.Underlying())
			case *types.Struct:
				for i := range t.NumFields() {
					opts := strings.SplitN(reflect.StructTag(t.Tag(i)).Get("json"), ",", 2)
					if len(opts) == 2 && (strings.Contains(opts[1], "omitempty") || strings.Contains(opts[1], "omitzero")) {
						pass.Reportf(t.Field(i).Pos(), "%s: drop omitempty/omitzero; API responses return every field", t.Field(i).Name())
					}
					walk(t.Field(i).Type())
				}
			}
		}
		for _, f := range pass.Files {
			if isTest(pass, f) {
				continue
			}
			for _, d := range f.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok {
					if _, params, result, ok := handlerSig(pass, fd); ok {
						walk(params)
						walk(result)
					}
				}
			}
		}
		return nil, nil
	},
}

var slopComment = &analysis.Analyzer{
	Name: "slopcomment",
	Doc:  "no separator-banner comments and no commented-out code",
	Run: func(pass *analysis.Pass) (any, error) {
		for _, f := range pass.Files {
			if ast.IsGenerated(f) {
				continue
			}
			for _, g := range f.Comments {
				var lines []string
				for _, c := range g.List {
					text, ok := strings.CutPrefix(c.Text, "//")
					if !ok {
						break
					}
					if banner.MatchString(text) {
						pass.Reportf(c.Pos(), "drop the separator banner; split the file or let declarations speak")
					}
					lines = append(lines, text)
				}
				if len(lines) == len(g.List) && isCommentedCode(lines) {
					pass.Reportf(g.Pos(), "delete commented-out code; git keeps history")
				}
			}
		}
		return nil, nil
	},
}

// isCommentedCode reports whether a //-comment group of at least two lines parses as Go
// and has a code token: prose like "v2/otp/request" parses as division. Doc-comment code
// blocks (every line "//\t...") are examples, not dead code.
func isCommentedCode(lines []string) bool {
	if len(lines) < 2 || strings.HasPrefix(strings.TrimSpace(lines[0]), "Output:") {
		return false
	}
	example := true
	for _, l := range lines {
		if l != "" && !strings.HasPrefix(l, "\t") {
			example = false
		}
	}
	if example {
		return false
	}
	src := strings.Join(lines, "\n")
	if !codeToken.MatchString(src) {
		return false
	}
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, "", "package p\nfunc _() {\n"+src+"\n}", 0); err == nil {
		return true
	}
	_, err := parser.ParseFile(fset, "", "package p\n"+src, 0)
	return err == nil
}

var zeroDecl = &analysis.Analyzer{
	Name: "zerodecl",
	Doc:  "declare a zero-valued variable with var x T, not x := 0 / \"\" / false / T{}",
	Run: func(pass *analysis.Pass) (any, error) {
		check := func(stmts []ast.Stmt) {
			for _, s := range stmts {
				as, ok := s.(*ast.AssignStmt)
				if !ok || as.Tok != token.DEFINE || len(as.Lhs) != 1 || len(as.Rhs) != 1 {
					continue
				}
				id, ok := as.Lhs[0].(*ast.Ident)
				if !ok || id.Name == "_" || pass.TypesInfo.Defs[id] == nil || !isZeroLit(pass, as.Rhs[0]) {
					continue
				}
				typ := types.TypeString(pass.TypesInfo.Defs[id].Type(), func(p *types.Package) string {
					if p == pass.Pkg {
						return ""
					}
					return p.Name()
				})
				pass.Reportf(as.Pos(), "%s is the zero value; write var %s %s", id.Name, id.Name, typ)
			}
		}
		for _, f := range pass.Files {
			if ast.IsGenerated(f) {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.BlockStmt:
					check(n.List)
				case *ast.CaseClause:
					check(n.Body)
				case *ast.CommClause:
					check(n.Body)
				}
				return true
			})
		}
		return nil, nil
	},
}

// isZeroLit reports whether e spells a zero value literally: 0, "", false, T(0), or an
// empty struct literal. Named constants that happen to be zero (iota enums) don't count,
// and neither do []T{} / map[K]V{}, which are non-nil unlike their var form.
func isZeroLit(pass *analysis.Pass, e ast.Expr) bool {
	switch e := e.(type) {
	case *ast.BasicLit:
		v := pass.TypesInfo.Types[e].Value
		switch v.Kind() {
		case constant.String:
			return constant.StringVal(v) == ""
		case constant.Int, constant.Float:
			return constant.Sign(v) == 0
		}
	case *ast.Ident:
		return e.Name == "false" && pass.TypesInfo.Uses[e] == types.Universe.Lookup("false")
	case *ast.CallExpr:
		return len(e.Args) == 1 && pass.TypesInfo.Types[e.Fun].IsType() && isZeroLit(pass, e.Args[0])
	case *ast.CompositeLit:
		_, isStruct := pass.TypesInfo.TypeOf(e).Underlying().(*types.Struct)
		return len(e.Elts) == 0 && isStruct
	}
	return false
}

var exportFirst = &analysis.Analyzer{
	Name: "exportfirst",
	Doc:  "declare a file's exported funcs, methods and vars above its unexported ones",
	Run: func(pass *analysis.Pass) (any, error) {
		if pass.Pkg.Name() == "main" {
			return nil, nil
		}
		for _, f := range pass.Files {
			if ast.IsGenerated(f) || isTest(pass, f) {
				continue
			}
			var firstFunc, firstVar *ast.Ident
			check := func(first **ast.Ident, id *ast.Ident, exported bool, kind string) {
				if !exported {
					if *first == nil {
						*first = id
					}
					return
				}
				if *first != nil {
					pass.Reportf(id.Pos(), "exported %s is declared below unexported %s (line %d); move exported %s above unexported ones",
						id.Name, (*first).Name, pass.Fset.Position((*first).Pos()).Line, kind)
				}
			}
			for _, d := range f.Decls {
				switch d := d.(type) {
				case *ast.FuncDecl:
					if d.Name.Name != "init" {
						check(&firstFunc, d.Name, isExportedFunc(d), "funcs")
					}
				case *ast.GenDecl:
					if d.Tok != token.VAR {
						continue
					}
					for _, spec := range d.Specs {
						for _, id := range spec.(*ast.ValueSpec).Names {
							if id.Name != "_" {
								check(&firstVar, id, id.IsExported(), "vars")
							}
						}
					}
				}
			}
		}
		return nil, nil
	},
}

// isExportedFunc treats a method as exported only when its receiver type is too:
// an exported method on an unexported type isn't part of the package API.
func isExportedFunc(fd *ast.FuncDecl) bool {
	if !fd.Name.IsExported() {
		return false
	}
	if fd.Recv == nil || len(fd.Recv.List) == 0 {
		return true
	}
	t := fd.Recv.List[0].Type
	if s, ok := t.(*ast.StarExpr); ok {
		t = s.X
	}
	switch x := t.(type) {
	case *ast.IndexExpr:
		t = x.X
	case *ast.IndexListExpr:
		t = x.X
	}
	id, ok := t.(*ast.Ident)
	return ok && id.IsExported()
}

var testFile = &analysis.Analyzer{
	Name: "testfile",
	Doc:  "name a test file after the source file it tests (foo.go → foo_test.go), and keep in it only tests that use foo.go",
	Run: func(pass *analysis.Pass) (any, error) {
		helpers := map[types.Object]*ast.FuncDecl{}
		for _, f := range pass.Files {
			if !isTest(pass, f) {
				continue
			}
			for _, d := range f.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok {
					helpers[pass.TypesInfo.Defs[fd.Name]] = fd
				}
			}
		}
		target := strings.TrimSuffix(pass.Pkg.Path(), "_test")
		for _, f := range pass.Files {
			path := pass.Fset.Position(f.Package).Filename
			name := filepath.Base(path)
			if !strings.HasSuffix(name, "_test.go") || ast.IsGenerated(f) {
				continue
			}
			if name == "main_test.go" {
				pass.Reportf(f.Package, "no main_test.go; test the code in the test file of the source file that declares it")
				continue
			}
			src := strings.TrimSuffix(name, "_test.go") + ".go"
			if _, err := os.Stat(filepath.Join(filepath.Dir(path), src)); err != nil {
				pass.Reportf(f.Package, "test file %s has no source file %s; move its tests into the test file of the source they cover, as t.Run subtests", name, src)
				continue
			}
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Recv != nil || !isTestFunc(fd.Name.Name) {
					continue
				}
				used := testedFiles(pass, fd, target, helpers)
				if used[src] > 0 {
					continue
				}
				var best string
				for file, n := range used {
					if best == "" || n > used[best] || n == used[best] && file < best {
						best = file
					}
				}
				if best == "" {
					pass.Reportf(fd.Name.Pos(), "%s uses nothing declared in %s; move it to the test file of the source it tests", fd.Name.Name, src)
					continue
				}
				pass.Reportf(fd.Name.Pos(), "%s uses nothing declared in %s; move it to %s, next to %s",
					fd.Name.Name, src, strings.TrimSuffix(best, ".go")+"_test.go", best)
			}
		}
		return nil, nil
	},
}

// isTestFunc matches the names go test runs as tests, except TestMain.
func isTestFunc(name string) bool {
	rest, ok := strings.CutPrefix(name, "Test")
	return ok && rest != "Main" && (rest == "" || !unicode.IsLower([]rune(rest)[0]))
}

// testedFiles counts, per non-test source file of the package under test, the uses
// inside fd of things that file declares, following calls into test helpers.
func testedFiles(pass *analysis.Pass, fd *ast.FuncDecl, target string, helpers map[types.Object]*ast.FuncDecl) map[string]int {
	used := map[string]int{}
	seen := map[*ast.FuncDecl]bool{}
	var visit func(*ast.FuncDecl)
	visit = func(fd *ast.FuncDecl) {
		seen[fd] = true
		ast.Inspect(fd.Body, func(n ast.Node) bool {
			id, ok := n.(*ast.Ident)
			if !ok {
				return true
			}
			obj := pass.TypesInfo.Uses[id]
			if h := helpers[obj]; h != nil {
				if !seen[h] {
					visit(h)
				}
				return true
			}
			if obj == nil || obj.Pkg() == nil || obj.Pkg().Path() != target {
				return true
			}
			if file := filepath.Base(pass.Fset.Position(obj.Pos()).Filename); !strings.HasSuffix(file, "_test.go") {
				used[file]++
			}
			return true
		})
	}
	visit(fd)
	return used
}

var (
	snakeName = regexp.MustCompile(`^[A-Za-z0-9]+(_[A-Za-z0-9]+)+$`)
	camelName = regexp.MustCompile(`^[A-Za-z][a-z0-9]*([A-Z][a-z0-9]*)+$`)
	camelCut  = regexp.MustCompile(`([a-z0-9])([A-Z])`)
)

var testName = &analysis.Analyzer{
	Name: "testname",
	Doc:  "_ in a test name only splits TestType_Method, a scenario is a t.Run case; t.Run names are lowercase words with spaces (\"not found\"): no snake_case, camelCase or /",
	Run: func(pass *analysis.Pass) (any, error) {
		scope := targetScope(pass)
		for _, f := range pass.Files {
			if !isTest(pass, f) {
				continue
			}
			for _, d := range f.Decls {
				if fd, ok := d.(*ast.FuncDecl); ok && fd.Recv == nil && isTestFunc(fd.Name.Name) {
					checkTestFuncName(pass, scope, fd.Name)
				}
			}
			ast.Inspect(f, func(n ast.Node) bool {
				call, ok := n.(*ast.CallExpr)
				if !ok || len(call.Args) != 2 || !isTMethod(pass, call, "Run") {
					return true
				}
				lit, ok := call.Args[0].(*ast.BasicLit)
				if !ok || lit.Kind != token.STRING {
					return true
				}
				name, err := strconv.Unquote(lit.Value)
				if err != nil {
					return true
				}
				switch {
				case strings.Contains(name, "/"):
					pass.Reportf(lit.Pos(), "subtest name %q has a /, which -run reads as a subtest separator; reword it", name)
				case snakeName.MatchString(name) || camelName.MatchString(name):
					pass.Reportf(lit.Pos(), "subtest name %q: write lowercase words with spaces, e.g. %q", name, caseName(name))
				}
				return true
			})
		}
		return nil, nil
	},
}

// checkTestFuncName allows _ in a test name only as TestType_Method (or Test_unexported);
// anything after the func or method is a scenario, which belongs in a t.Run case.
func checkTestFuncName(pass *analysis.Pass, scope *types.Scope, id *ast.Ident) {
	head, rest, ok := strings.Cut(strings.TrimPrefix(id.Name, "Test"), "_")
	if !ok || head == "" {
		return
	}
	if tn, ok := scope.Lookup(head).(*types.TypeName); ok {
		method, after, _ := strings.Cut(rest, "_")
		if obj, _, _ := types.LookupFieldOrMethod(types.NewPointer(tn.Type()), true, tn.Pkg(), method); obj != nil {
			if after == "" {
				return
			}
			head, rest = head+"_"+method, after
		}
	}
	pass.Reportf(id.Pos(), "%s: _ in a test name is only for TestType_Method; make %q a t.Run(%q) case in Test%s",
		id.Name, rest, caseName(rest), head)
}

// targetScope is the scope of the package a test file tests: its own, or for an
// external foo_test package, the foo it imports.
func targetScope(pass *analysis.Pass) *types.Scope {
	target, external := strings.CutSuffix(pass.Pkg.Path(), "_test")
	if external {
		for _, imp := range pass.Pkg.Imports() {
			if imp.Path() == target {
				return imp.Scope()
			}
		}
	}
	return pass.Pkg.Scope()
}

// caseName turns a snake_case or camelCase name into lowercase words.
func caseName(name string) string {
	return strings.ToLower(strings.ReplaceAll(camelCut.ReplaceAllString(name, "$1 $2"), "_", " "))
}

var testCleanup = &analysis.Analyzer{
	Name: "testcleanup",
	Doc:  "no defer tearing down what a parallel t.Run subtest uses: the subtest runs after the func returns, so use t.Cleanup",
	Run: func(pass *analysis.Pass) (any, error) {
		for _, f := range pass.Files {
			if !isTest(pass, f) {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				var body *ast.BlockStmt
				switch n := n.(type) {
				case *ast.FuncDecl:
					body = n.Body
				case *ast.FuncLit:
					body = n.Body
				}
				if body != nil {
					checkDeferCleanup(pass, body)
				}
				return true
			})
		}
		return nil, nil
	},
}

// checkDeferCleanup reports each defer in body that tears down a variable a parallel
// subtest of body uses: the defer's own variables, plus those declared alongside them
// (ctx in ctx, cancel := ...).
func checkDeferCleanup(pass *analysis.Pass, body *ast.BlockStmt) {
	var defers []*ast.DeferStmt
	var subtests []*ast.FuncLit
	siblings := map[types.Object][]types.Object{}
	inspectOwn(body, func(n ast.Node) {
		switch n := n.(type) {
		case *ast.DeferStmt:
			defers = append(defers, n)
		case *ast.AssignStmt:
			var objs []types.Object
			for _, lhs := range n.Lhs {
				if id, ok := lhs.(*ast.Ident); ok && pass.TypesInfo.Defs[id] != nil {
					objs = append(objs, pass.TypesInfo.Defs[id])
				}
			}
			for _, o := range objs {
				siblings[o] = objs
			}
		case *ast.CallExpr:
			if len(n.Args) == 2 && isTMethod(pass, n, "Run") {
				if lit, ok := n.Args[1].(*ast.FuncLit); ok && callsParallel(pass, lit.Body) {
					subtests = append(subtests, lit)
				}
			}
		}
	})
	if len(subtests) == 0 {
		return
	}
	for _, d := range defers {
		torn := map[types.Object]bool{}
		ast.Inspect(d.Call, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok {
				if obj, ok := pass.TypesInfo.Uses[id].(*types.Var); ok && obj.Pos() >= body.Pos() && obj.Pos() < body.End() {
					torn[obj] = true
					for _, o := range siblings[obj] {
						torn[o] = true
					}
				}
			}
			return true
		})
		if name := usedIn(pass, subtests, torn); name != "" {
			pass.Reportf(d.Pos(), "defer runs when this func returns, but a parallel subtest still uses %s after that; use t.Cleanup", name)
		}
	}
}

// usedIn is the first of objs that any of lits uses, or "".
func usedIn(pass *analysis.Pass, lits []*ast.FuncLit, objs map[types.Object]bool) string {
	var name string
	for _, lit := range lits {
		ast.Inspect(lit.Body, func(n ast.Node) bool {
			if id, ok := n.(*ast.Ident); ok && name == "" && objs[pass.TypesInfo.Uses[id]] {
				name = id.Name
			}
			return name == ""
		})
	}
	return name
}

// inspectOwn visits the nodes of body that run in its own func, not in nested func literals.
func inspectOwn(body *ast.BlockStmt, visit func(ast.Node)) {
	ast.Inspect(body, func(n ast.Node) bool {
		if _, ok := n.(*ast.FuncLit); ok {
			return false
		}
		if n != nil {
			visit(n)
		}
		return true
	})
}

func callsParallel(pass *analysis.Pass, body *ast.BlockStmt) bool {
	var found bool
	inspectOwn(body, func(n ast.Node) {
		if call, ok := n.(*ast.CallExpr); ok && isTMethod(pass, call, "Parallel") {
			found = true
		}
	})
	return found
}

// isTMethod reports whether call is (*testing.T).<name>.
func isTMethod(pass *analysis.Pass, call *ast.CallExpr, name string) bool {
	fn, ok := typeutil.Callee(pass.TypesInfo, call).(*types.Func)
	if !ok || fn.Name() != name || fn.Pkg() == nil || fn.Pkg().Path() != "testing" {
		return false
	}
	recv := fn.Signature().Recv()
	ptr, ok := recv.Type().(*types.Pointer)
	return ok && ptr.Elem().(*types.Named).Obj().Name() == "T"
}

var pkgAlias = &analysis.Analyzer{
	Name: "pkgalias",
	Doc:  "no pkg-prefixed or -suffixed import alias (userpkg, pkguser); check for an import cycle or name clash first",
	Run: func(pass *analysis.Pass) (any, error) {
		for _, f := range pass.Files {
			for _, imp := range f.Imports {
				if imp.Name == nil {
					continue
				}
				name := strings.ToLower(imp.Name.Name)
				if name != "pkg" && (strings.HasPrefix(name, "pkg") || strings.HasSuffix(name, "pkg")) {
					pass.Reportf(imp.Pos(), "import alias %s: check for an import cycle or name clash first; drop the alias, or use {module}v1 for a real clash", imp.Name.Name)
				}
			}
		}
		return nil, nil
	},
}

var kindSuffix = &analysis.Analyzer{
	Name: "kindsuffix",
	Doc:  "a variable name doesn't repeat its type's kind: users, not usersMap / userSlice / nameStr / countInt",
	Run: func(pass *analysis.Pass) (any, error) {
		for id, obj := range pass.TypesInfo.Defs {
			v, ok := obj.(*types.Var)
			if !ok || v.Embedded() {
				continue
			}
			for _, w := range kindWords(v.Type()) {
				base, ok := strings.CutSuffix(id.Name, w)
				if !ok || base == "" {
					continue
				}
				// tagStr beside tag := reflect.StructTag(tagStr): the suffix tells the two forms apart.
				if !inLocalScope(pass, v.Parent(), base) {
					pass.Reportf(id.Pos(), "%s: drop the %q suffix; the type (%s) already says it", id.Name, w, v.Type())
				}
				break
			}
		}
		return nil, nil
	},
}

// inLocalScope reports whether name is declared in s or an enclosing function scope.
func inLocalScope(pass *analysis.Pass, s *types.Scope, name string) bool {
	for ; s != nil && s != pass.Pkg.Scope(); s = s.Parent() {
		if s.Lookup(name) != nil {
			return true
		}
	}
	return false
}

// kindWords returns the name suffixes that only restate t's underlying kind.
func kindWords(t types.Type) []string {
	switch u := t.Underlying().(type) {
	case *types.Map:
		return []string{"Map"}
	case *types.Slice, *types.Array:
		return []string{"Slice", "Array", "Arr"}
	case *types.Chan:
		return []string{"Chan"}
	case *types.Basic:
		switch info := u.Info(); {
		case info&types.IsString != 0:
			return []string{"String", "Str"}
		case info&types.IsInteger != 0:
			return []string{"Int"}
		case info&types.IsFloat != 0:
			return []string{"Float"}
		case info&types.IsBoolean != 0:
			return []string{"Bool"}
		}
	}
	return nil
}

var stutter = &analysis.Analyzer{
	Name: "stutter",
	Doc:  "exported names don't repeat the package name: booking.Service, not booking.BookingService or booking.ServiceBooking; chat.New, not chat.NewChat",
	Run: func(pass *analysis.Pass) (any, error) {
		pkg := pass.Pkg.Name()
		if pkg == "main" {
			return nil, nil
		}
		for _, f := range pass.Files {
			if ast.IsGenerated(f) || isTest(pass, f) {
				continue
			}
			for _, id := range topLevelNames(f) {
				name := id.Name
				if !ast.IsExported(name) {
					continue
				}
				if len(name) > len(pkg) && strings.EqualFold(name[:len(pkg)], pkg) &&
					(unicode.IsUpper(rune(name[len(pkg)])) || unicode.IsDigit(rune(name[len(pkg)]))) {
					pass.Reportf(id.Pos(), "%s stutters as %s.%s; name it %s", name, pkg, name, name[len(pkg):])
				} else if strings.EqualFold(name, "New"+pkg) {
					pass.Reportf(id.Pos(), "%s stutters as %s.%s; name it New", name, pkg, name)
				} else if i := len(name) - len(pkg); i > 0 && strings.EqualFold(name[i:], pkg) &&
					unicode.IsUpper(rune(name[i])) && (unicode.IsLower(rune(name[i-1])) || unicode.IsDigit(rune(name[i-1]))) {
					pass.Reportf(id.Pos(), "%s stutters as %s.%s; name it %s", name, pkg, name, name[:i])
				}
			}
		}
		return nil, nil
	},
}

const singleUseMaxLines = 30

var singleUse = &analysis.Analyzer{
	Name: "singleuse",
	Doc:  "small unexported funcs in handler packages need 2+ callers; inline the others or mark them \"// helperscan:keep <reason>\"",
	Run: func(pass *analysis.Pass) (any, error) {
		if !isHandlerPkg(pass) {
			return nil, nil
		}
		// Uses also count value uses (callbacks) and recursion, which can't be inlined.
		calls, uses := map[types.Object]int{}, map[types.Object]int{}
		for _, f := range pass.Files {
			if isTest(pass, f) {
				continue
			}
			ast.Inspect(f, func(n ast.Node) bool {
				switch n := n.(type) {
				case *ast.CallExpr:
					if fn, ok := typeutil.Callee(pass.TypesInfo, n).(*types.Func); ok {
						calls[fn.Origin()]++
					}
				case *ast.Ident:
					if fn, ok := pass.TypesInfo.Uses[n].(*types.Func); ok {
						uses[fn.Origin()]++
					}
				}
				return true
			})
		}
		for _, f := range pass.Files {
			if ast.IsGenerated(f) || isTest(pass, f) {
				continue
			}
			for _, d := range f.Decls {
				fd, ok := d.(*ast.FuncDecl)
				if !ok || fd.Recv != nil || fd.Body == nil || fd.Name.IsExported() ||
					strings.Contains(fd.Doc.Text(), "helperscan:keep") {
					continue
				}
				lines := pass.Fset.Position(fd.End()).Line - pass.Fset.Position(fd.Pos()).Line + 1
				fn := pass.TypesInfo.Defs[fd.Name]
				if lines <= singleUseMaxLines && calls[fn] == 1 && uses[fn] == 1 {
					pass.Reportf(fd.Name.Pos(), "%s has only 1 caller; inline it, or mark it \"// helperscan:keep <reason>\"", fd.Name.Name)
				}
			}
		}
		return nil, nil
	},
}

// topLevelNames returns the names f declares at package level, methods excluded.
func topLevelNames(f *ast.File) []*ast.Ident {
	var ids []*ast.Ident
	for _, d := range f.Decls {
		switch d := d.(type) {
		case *ast.FuncDecl:
			if d.Recv == nil {
				ids = append(ids, d.Name)
			}
		case *ast.GenDecl:
			for _, s := range d.Specs {
				switch s := s.(type) {
				case *ast.TypeSpec:
					ids = append(ids, s.Name)
				case *ast.ValueSpec:
					ids = append(ids, s.Names...)
				}
			}
		}
	}
	return ids
}

// scannedSchemas keeps each schema directory to one scan per run, whichever package reaches it first.
var scannedSchemas sync.Map

var sqlComment = &analysis.Analyzer{
	Name: "sqlcomment",
	Doc:  "no -- or /* */ comments in schema/*.sql",
	Run: func(pass *analysis.Pass) (any, error) {
		if len(pass.Files) == 0 {
			return nil, nil
		}
		dir := schemaDir(filepath.Dir(pass.Fset.Position(pass.Files[0].Package).Filename))
		if dir == "" {
			return nil, nil
		}
		if _, done := scannedSchemas.LoadOrStore(dir, true); done {
			return nil, nil
		}
		return nil, filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || filepath.Ext(path) != ".sql" {
				return err
			}
			src, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			tf := pass.Fset.AddFile(path, -1, len(src))
			tf.SetLinesForContent(src)
			for _, off := range sqlComments(src) {
				pass.Reportf(tf.Pos(off), "no comments in schema SQL; delete it")
			}
			return nil
		})
	},
}

// schemaDir finds the schema/ directory at or above dir, stopping at the module root.
func schemaDir(dir string) string {
	for {
		if fi, err := os.Stat(filepath.Join(dir, "schema")); err == nil && fi.IsDir() {
			return filepath.Join(dir, "schema")
		}
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return ""
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

// sqlComments returns the byte offset of each -- and /* */ comment in src, skipping
// '...' strings and "..." identifiers. A doubled single quote inside a string needs no special case:
// it closes the string and the next quote reopens it.
func sqlComments(src []byte) []int {
	var offs []int
	for i := 0; i < len(src); i++ {
		switch {
		case src[i] == '\'' || src[i] == '"':
			q := src[i]
			for i++; i < len(src) && src[i] != q; i++ {
			}
		case bytes.HasPrefix(src[i:], []byte("--")):
			offs = append(offs, i)
			for i < len(src) && src[i] != '\n' {
				i++
			}
		case bytes.HasPrefix(src[i:], []byte("/*")):
			offs = append(offs, i)
			end := bytes.Index(src[i+2:], []byte("*/"))
			if end < 0 {
				return offs
			}
			i += end + 3
		}
	}
	return offs
}
