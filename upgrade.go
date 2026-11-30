package main

import (
	"flag"
	"fmt"
	"os"
	"os/exec"
)

// runUpgrade moves the repo's gostyle tool to a new version, then reinstalls the skills.
// The skills step runs `go tool gostyle` as a new process because this binary is still
// the old version and would write the old skills.
func runUpgrade(args []string) {
	flags := flag.NewFlagSet("gostyle upgrade", flag.ExitOnError)
	dir := flags.String("dir", ".claude/skills", "directory to install the skills into")
	flags.Usage = func() {
		fmt.Fprintln(os.Stderr, "usage: gostyle upgrade [-dir .claude/skills] [version]")
		flags.PrintDefaults()
	}
	_ = flags.Parse(args)
	if flags.NArg() > 1 {
		flags.Usage()
		os.Exit(2)
	}
	ver := "latest"
	if flags.NArg() == 1 {
		ver = flags.Arg(0)
	}
	run("go", "get", "-tool", "github.com/xkamail/gostyle@"+ver)
	run("go", "tool", "gostyle", "skills", "install", "-dir", *dir)
	run("go", "tool", "gostyle", "version")
}

func run(name string, args ...string) {
	cmd := exec.Command(name, args...)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Run(); err != nil {
		os.Exit(1)
	}
}
