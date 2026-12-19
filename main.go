// Command gostyle enforces and audits Go style for pgctx + arpc codebases.
//
//	gostyle lint ./...                   # analyzers; exits non-zero on findings
//	gostyle lint -acronym=false ./...    # disable one rule
//	gostyle lint -custom ./dir ./...     # also run the repo's own analyzers with go run
//	gostyle helpers ./...                # small, rarely-called funcs as JSON (helper-review)
//	gostyle helpers -tests ./...         # same for _test.go helpers, with same-body duplicates
//	gostyle comments ./...               # narration-comment candidates as JSON (comment-review)
//	gostyle comments -lines ./...        # same, as file:line: message for reviewdog
//	gostyle skills install               # write the review skills into .claude/skills
//	gostyle upgrade [version]            # go get -tool the new version, then reinstall skills
//	gostyle version                      # print the gostyle version
//
// lint knows a package is a handler when it sits under <module>/api, /apis or /backoffice,
// and a worker under <module>/worker, where <module> is the analyzed package's own module.
// Repo-specific settings are flags: -moneydecimal.words / -moneydecimal.extra name the
// money fields, -validfirst.authfirst=<tree> lets an authorize* call precede Valid().
//
// helpers never fails: whether a helper earns its name is a judgment call. A func is
// skipped when its doc comment contains "helperscan:keep", when it is referenced as a value,
// or when it lives in a generated or _test.go file. With -tests it scans only _test.go files,
// counts test callers as callers, and also lists any helper whose body matches another's
// apart from local names (helpers copied between packages).
//
// comments never fails either. It scans every // comment except the package doc and the
// doc or trailing comment of an exported func, type, const, var or struct field, because
// godoc and generated OpenAPI specs read them. The unambiguous cases (banners, multi-line
// commented-out code) are lint's slopcomment rule.
package main

import (
	"fmt"
	"os"
	"runtime/debug"
)

const usage = "usage: gostyle <lint|helpers|comments|skills|upgrade|version> [flags] <packages>"

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
	cmd, args := os.Args[1], os.Args[2:]
	switch cmd {
	case "lint":
		dir, rest, pkgs, err := splitCustom(args)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(2)
		}
		if dir != "" {
			if err := runCustomLint(dir, rest, pkgs); err != nil {
				fmt.Fprintln(os.Stderr, "gostyle lint:", err)
				os.Exit(1)
			}
			return
		}
		os.Args = append([]string{"gostyle lint"}, args...)
		runLint()
	case "helpers":
		runHelpers(args)
	case "comments":
		runComments(args)
	case "skills":
		runSkills(args)
	case "upgrade":
		runUpgrade(args)
	case "version":
		fmt.Println(version())
	default:
		fmt.Fprintln(os.Stderr, usage)
		os.Exit(2)
	}
}

// version is the module version Go stamped into the binary: vX.Y.Z when run as
// `go tool gostyle` or installed with `go install ...@vX.Y.Z`, "(devel)" from a checkout.
func version() string {
	bi, ok := debug.ReadBuildInfo()
	if !ok {
		return "(unknown)"
	}
	return bi.Main.Version
}
