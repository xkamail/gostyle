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
