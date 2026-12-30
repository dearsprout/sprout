package exec

import (
	"encoding/json"
	"github.com/dearsprout/sprout/internal/shared/redact"
	"runtime"
	"strings"
)

// Only recognized literal arguments can enter the automatic path.
func (c Command) directScope() (scope, description string) {
	if c.Name == "compound" || c.extended(false) {
		return "workspace", "inspect workspace"
	}
	if c.SystemQuery() {
		return "system", "read system information"
	}
	switch c.Name {
	case "df":
		return "workspace", "print free disk space"
	case "pwd":
		return "workspace", "print current folder"
	case "echo":
		return "workspace", "print text"
	case "uname":
		for _, arg := range c.Args {
			if !strings.HasPrefix(arg, "-") || strings.Trim(arg, "-amnoprsv") != "" {
				return "", ""
			}
		}
		return "workspace", "print system version"
	case "sleep":
		for _, arg := range c.Args {
			if strings.Contains(strings.ToLower(arg), "inf") {
				return "", ""
			}
		}
		return "workspace", "wait"
	}
	action, files := c.workspaceFiles()
	if action == "" {
		return "", ""
	}
	if len(files) == 0 {
		files = []string{"."}
	}
	return "workspace", action + " " + strings.Join(files, ", ")
}

// The same option walk determines eligibility and collects every file.
// File-valued options must be separate so ParseCommand checks the whole path.
func (c Command) workspaceFiles() (action string, files []string) {
	var flags, values string
	minArgs := 1
	switch c.Name {
	case "ls":
		return "list folder", c.directoryFiles()
	case "mkdir":
		return "create folder", c.directoryFiles()
	case "du":
		action, flags, values, minArgs = "measure size of", "ahksmx", "d", 0
	case "touch":
		action, flags, values = "create empty file", "acfmh", "Adrt"
	case "wc":
		action, flags = "count lines of", "clmw"
	case "cat":
		action, flags = "read file", "benstuv"
	case "head", "tail":
		action, flags, values = "read file", "qv", "nc"
	case "cut":
		action, flags, values = "read file", "s", "bcdf"
	case "grep":
		action, flags, values, minArgs = "search in", "EFGHILabchilnoqrsvwx", "ABCmef", 2
	default:
		return "", nil
	}

	args := c.Args
	endOptions := false
	for len(args) > 0 && strings.HasPrefix(args[0], "-") {
		opt := args[0][1:]
		args = args[1:]
		if opt == "" {
			return "", nil
		}
		if opt == "-" {
			endOptions = true
			break
		}
		if (c.Name == "head" || c.Name == "tail") && strings.Trim(opt, "0123456789") == "" {
			continue
		}
		for i, flag := range opt {
			if strings.ContainsRune(flags, flag) {
				continue
			}
			if !strings.ContainsRune(values, flag) {
				return "", nil
			}
			value := opt[i+1:]
			fileValue := c.Name == "touch" && flag == 'r' || c.Name == "grep" && flag == 'f'
			if fileValue && value != "" {
				return "", nil
			}
			if value == "" {
				if len(args) == 0 || strings.HasPrefix(args[0], "-") {
					return "", nil
				}
				value, args = args[0], args[1:]
			}
			if fileValue {
				files = append(files, value)
			}
			switch {
			case c.Name == "grep" && (flag == 'e' || flag == 'f'):
				minArgs = 1 // The pattern was supplied by the option.
			case c.Name == "cut" || c.Name == "touch":
				// Selectors, delimiters, and timestamps.
			default:
				if strings.Trim(value, "0123456789") != "" {
					return "", nil
				}
			}
			break // The value consumes the rest of this option group.
		}
	}
	if len(args) < minArgs {
		return "", nil
	}
	for _, arg := range args {
		// Reject stdin, legacy +Nf and options that utilities could reorder.
		if arg == "-" || !endOptions && (strings.HasPrefix(arg, "-") || strings.HasPrefix(arg, "+")) {
			return "", nil
		}
	}
	if c.Name == "grep" && minArgs == 2 {
		args = args[1:] // Positional search pattern.
	}
	return action, append(files, args...)
}

// ls and mkdir accept an empty operand list and have no file-valued options.
// BSD ls -D consumes a date format. GNU ls -D consumes no argument.
func (c Command) directoryFiles() []string {
	values := "m"
	if c.Name == "ls" {
		values = "D"
		if runtime.GOOS == "linux" {
			values = "ITw"
		}
	}
	args := c.Args
	for len(args) > 0 && strings.HasPrefix(args[0], "-") && args[0] != "-" {
		opt := args[0]
		args = args[1:]
		if opt == "--" {
			break
		}
		consume := false
		if strings.HasPrefix(opt, "--") {
			switch opt {
			case "--mode":
				consume = c.Name == "mkdir"
			case "--block-size", "--format", "--hide", "--ignore", "--indicator-style", "--quoting-style", "--sort", "--tabsize", "--time", "--time-style", "--width":
				consume = c.Name == "ls" && runtime.GOOS == "linux"
			}
		} else if i := strings.IndexAny(opt, values); i >= 0 {
			consume = i == len(opt)-1 // Otherwise the rest of this group is the value.
		}
		if consume && len(args) > 0 {
			args = args[1:]
		}
	}
	return args
}

func (c Command) Review() (string, string) {
	if c.Automatic() {
		return c.directScope()
	}
	return "shell", ""
}

// Operation gives the reviewer the redacted command and where it runs. Effects
// are left to the reviewer: matching characters misreads quoted text and inline
// scripts, such as markup taken for redirections or paths.
func (c Command) Operation() string {
	raw := redact.Text(c.Raw)
	dir := "助理主目录"
	if c.Workdir != "" {
		dir = redact.Text(c.Workdir)
		if !strings.HasPrefix(c.Workdir, "/") && !strings.HasPrefix(c.Workdir, "~") {
			dir = "助理主目录/" + dir
		}
	}
	runner := "/bin/bash --noprofile --norc -c"
	if c.Automatic() && len(c.Steps) == 0 {
		runner = "固定 argv"
	}
	b, _ := json.Marshal(map[string]string{"工作目录": dir, "命令原文": raw, "执行方式": runner})
	return string(b)
}
