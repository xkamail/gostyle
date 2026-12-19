# gostyle

Go style checks for pgctx + arpc codebases, plus the AI-agent review skills that use them, in one binary.

## Install

Per repo (recommended: it pins the version in `go.mod`, so lint and skills match everywhere, CI included):

```sh
go get -tool github.com/xkamail/gostyle@latest   # run from the repo root
go tool gostyle skills install                   # write the review skills into .claude/skills
```

Then point the repo's lint at it, e.g. a Makefile target:

```make
lint:
	go tool gostyle lint ./...
```

Globally, to run `gostyle` outside a repo that pins it:

```sh
go install github.com/xkamail/gostyle@latest
```

To upgrade a repo, run `go tool gostyle upgrade` (or `upgrade vX.Y.Z`): it runs `go get -tool` for the new version,
then the new version's `skills install` (pass `-dir` if the skills live elsewhere). Then lint and commit.
Check the installed version with `go tool gostyle version` (or `gostyle version` for the global binary).

## Usage

```sh
go tool gostyle lint ./...              # analyzers, non-zero exit on findings (-<rule>=false disables one)
go tool gostyle helpers ./...           # small, rarely-called funcs as JSON
go tool gostyle helpers -tests ./...    # same for _test.go helpers, plus copies with the same body
go tool gostyle comments [-lines] ./... # narration-comment candidates as JSON (or file:line lines)
go tool gostyle skills install          # write go-review / helper-review / comment-review into .claude/skills
go tool gostyle upgrade [vX.Y.Z]        # bump the pinned version and reinstall the skills
go tool gostyle version                 # print the pinned version (also stamped into each installed SKILL.md)
```

Rules: `pgiter`, `sqlstyle`, `sqlargs`, `sharedsql`, `discardederr`, `handlererr`, `wraperr`, `stdlog`, `ctxbackground`,
`acronym`, `moneydecimal`, `validfirst`, `omitempty`, `slopcomment`, `zerodecl`, `exportfirst`, `testfile`, `testname`, `testcleanup`, `sqlcomment`, `pkgalias`, `kindsuffix`, `stutter`, `singleuse`.
Run `go tool gostyle lint help` for each rule's description.

Per-repo settings are flags, e.g. `-moneydecimal.extra=credit,points` or `-validfirst.authfirst=admin`.

## Custom rules

To add your own rules, write a small command in your repo with the standard
[`go/analysis`](https://pkg.go.dev/golang.org/x/tools/go/analysis) API, e.g. `tools/lint/main.go`:

```go
package main

import (
	"go/ast"
	"go/token"
	"go/types"

	"golang.org/x/tools/go/analysis"
	"golang.org/x/tools/go/analysis/multichecker"
)

var sqlNull = &analysis.Analyzer{
	Name: "sqlnull",
	Doc:  "use pgsql.Null(&v) instead of sql.Null[T]",
	Run: func(pass *analysis.Pass) (any, error) {
		for id, obj := range pass.TypesInfo.Uses {
			if obj.Pkg() != nil && obj.Pkg().Path() == "database/sql" && obj.Name() == "Null" {
				pass.Reportf(id.Pos(), "use pgsql.Null(&v) instead of sql.Null[T]")
			}
		}
		return nil, nil
	},
}

var makeSlice = &analysis.Analyzer{
	Name: "makeslice",
	Doc:  "use items := make([]T, 0) instead of items := []T{}",
	Run: func(pass *analysis.Pass) (any, error) {
		for _, f := range pass.Files {
			ast.Inspect(f, func(n ast.Node) bool {
				as, ok := n.(*ast.AssignStmt)
				if !ok || as.Tok != token.DEFINE {
					return true
				}
				for _, rhs := range as.Rhs {
					lit, ok := rhs.(*ast.CompositeLit)
					if !ok || len(lit.Elts) > 0 {
						continue
					}
					if _, ok := pass.TypesInfo.TypeOf(lit).Underlying().(*types.Slice); ok {
						pass.Reportf(lit.Pos(), "use make instead of an empty slice literal")
					}
				}
				return true
			})
		}
		return nil, nil
	},
}

func main() { multichecker.Main(sqlNull, makeSlice) }
```

Run `go mod tidy`, then pass the directory to `lint`:

```sh
go tool gostyle lint -custom ./tools/lint ./...
```

This runs the built-in rules, then `go run ./tools/lint ./...`, and fails if either one fails.
Make `-custom` the last flag before the packages, and start the directory with `./`.
The other flags go only to the built-in rules.

## Skills

`skills install` writes three skills for AI agents. Claude Code reads `.claude/skills`; pass `-dir` for another agent's folder.

- `/go-review` reviews a diff, PR or package against the checklist, running `gostyle lint` first.
- `/helper-review` judges `gostyle helpers` candidates: keep, inline or delete.
- `/comment-review` judges `gostyle comments` candidates: keep, rewrite or delete.

`skills install` overwrites only the files it ships. Keep repo-specific review rules in
`.claude/skills/go-review/references/local.md`; the go-review skill always reads it, and install never touches it.
