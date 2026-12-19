package main

import (
	"os"
	"slices"
	"strings"
	"testing"
)

func TestSplitCustom(t *testing.T) {
	for name, tc := range map[string]struct {
		args    string
		dir     string
		rest    string
		pkgs    string
		wantErr bool
	}{
		"not set":            {args: "-acronym=false ./...", rest: "-acronym=false ./...", pkgs: "./..."},
		"space value":        {args: "-custom ./l ./a ./b", dir: "./l", rest: "./a ./b", pkgs: "./a ./b"},
		"equals value":       {args: "--custom=./l ./...", dir: "./l", rest: "./...", pkgs: "./..."},
		"after a flag value": {args: "-moneydecimal.extra credit -custom ./l ./...", dir: "./l", rest: "-moneydecimal.extra credit ./...", pkgs: "./..."},
		"no value":           {args: "-custom", wantErr: true},
		"empty value":        {args: "-custom= ./...", wantErr: true},
		"no packages":        {args: "-custom ./l", wantErr: true},
	} {
		dir, rest, pkgs, err := splitCustom(strings.Fields(tc.args))
		if (err != nil) != tc.wantErr {
			t.Errorf("%s: err = %v, wantErr %v", name, err, tc.wantErr)
		}
		if dir != tc.dir || !slices.Equal(rest, strings.Fields(tc.rest)) || !slices.Equal(pkgs, strings.Fields(tc.pkgs)) {
			t.Errorf("%s: splitCustom = %q, %q, %q", name, dir, rest, pkgs)
		}
	}
}

func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "lint" {
		main()
		return
	}
	os.Exit(m.Run())
}

func TestRunCustomLint(t *testing.T) {
	const builtinFailed, customFailed = "exit status 3", "exit status 1"
	for name, tc := range map[string]struct {
		pkgs []string
		want string
	}{
		"clean":        {[]string{"./testdata/custom/clean"}, ""},
		"sql.Null":     {[]string{"./testdata/custom/sqlnull"}, customFailed},
		"empty slice":  {[]string{"./testdata/custom/makeslice"}, customFailed},
		"builtin only": {[]string{"./testdata/custom/builtinonly"}, builtinFailed},
		"both":         {[]string{"./testdata/custom/builtinonly", "./testdata/custom/sqlnull"}, builtinFailed + "\n" + customFailed},
	} {
		var got string
		if err := runCustomLint("./testdata/custom/lint", tc.pkgs, tc.pkgs); err != nil {
			got = err.Error()
		}
		if got != tc.want {
			t.Errorf("%s: runCustomLint = %q, want %q", name, got, tc.want)
		}
	}
}
