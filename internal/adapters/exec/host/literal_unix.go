//go:build darwin || linux

package host

import (
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
)

// Resolve only host-installed programs, never a PATH supplied by a caller.
func systemProgram(name string) (string, error) {
	if name == "" || filepath.Base(name) != name {
		return "", execcontract.ErrInvalid
	}
	dirs := []string{"/usr/bin", "/bin", "/usr/sbin", "/sbin"}
	if runtime.GOOS == "darwin" {
		dirs = append(dirs, "/opt/homebrew/bin")
	}
	for _, dir := range dirs {
		path := filepath.Join(dir, name)
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
			return filepath.EvalSymlinks(path)
		}
	}
	return "", execcontract.ErrUnavailable
}

func literalPlan(c execcontract.Command) (string, []string, []string, error) {
	if len(c.Steps) == 0 {
		path, err := systemProgram(c.Name)
		return path, c.Args, []string{path}, err
	}
	var b strings.Builder
	programs := []string{"/bin/bash"}
	for _, step := range c.Steps {
		// Check in the sandbox at the point of use, after any preceding cd.
		// A directory operand would let diff choose additional input files.
		guarded := step.Name == "diff" || step.Name == "cd"
		if guarded {
			args := step.Args
			if step.Name == "diff" {
				if len(args) < 2 {
					return "", nil, nil, execcontract.ErrInvalid
				}
				args = args[len(args)-2:]
			}
			b.WriteString("if [[ 1")
			for _, name := range args {
				for component := filepath.Clean(name); component != "."; component = filepath.Dir(component) {
					if component == "/" || b.Len() > 64<<10 {
						return "", nil, nil, execcontract.ErrInvalid
					}
					b.WriteString(" && ! -L " + quoteWord(component))
				}
				if step.Name == "diff" {
					b.WriteString(" && -f " + quoteWord(name))
				}
			}
			b.WriteString(" ]]; then ")
		}
		if step.Name == "cd" {
			b.WriteString("builtin cd --")
		} else {
			path, err := systemProgram(step.Name)
			if err != nil {
				return "", nil, nil, err
			}
			if !slices.Contains(programs, path) {
				programs = append(programs, path)
			}
			b.WriteString(quoteWord(path))
		}
		for _, v := range step.Args {
			b.WriteByte(' ')
			b.WriteString(quoteWord(v))
		}
		for _, r := range step.Redirects {
			b.WriteByte(' ')
			b.WriteString(r)
		}
		if guarded {
			b.WriteString("; else (exit 2); fi")
		}
		if step.Next != "" {
			b.WriteString(" " + step.Next + " ")
		}
	}
	return programs[0], []string{"--noprofile", "--norc", "-c", b.String()}, programs, nil
}
func quoteWord(v string) string { return "'" + strings.ReplaceAll(v, "'", "'\\''") + "'" }
