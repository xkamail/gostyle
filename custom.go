package main

import (
	"errors"
	"os"
	"os/exec"
	"strings"
)

func splitCustom(args []string) (dir string, rest, pkgs []string, err error) {
	var found bool
	for i := 0; i < len(args); i++ {
		name, value, hasValue := strings.Cut(args[i], "=")
		if name != "-custom" && name != "--custom" {
			rest = append(rest, args[i])
			if strings.HasPrefix(args[i], "-") {
				pkgs = nil
			} else {
				pkgs = append(pkgs, args[i])
			}
			continue
		}
		if !hasValue && i+1 < len(args) {
			i++
			value = args[i]
		}
		found, dir, pkgs = true, value, nil
	}
	if found && (dir == "" || len(pkgs) == 0) {
		return "", nil, nil, errors.New("usage: gostyle lint [flags] -custom ./dir <packages>")
	}
	return dir, rest, pkgs, nil
}

func runCustomLint(dir string, rest, pkgs []string) error {
	self, err := os.Executable()
	if err != nil {
		return err
	}
	builtin := exec.Command(self, append([]string{"lint"}, rest...)...)
	custom := exec.Command("go", append([]string{"run", dir}, pkgs...)...)
	for _, cmd := range []*exec.Cmd{builtin, custom} {
		cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
		err = errors.Join(err, cmd.Run())
	}
	return err
}
