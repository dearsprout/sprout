package exec

import (
	"regexp"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"
)

// A step contains only decoded, literal argv. Operators and redirects are
// selected from fixed tokens. The sandbox never evaluates the original line.
type Step struct {
	Name      string
	Args      []string
	Redirects []string
	Next      string
}

func boundary(s string) bool { return s == "" || strings.ContainsRune(" |&;>", rune(s[0])) }

func parseLiteral(raw string) Command {
	review := Command{Raw: raw}
	if strings.ContainsAny(raw, "\\$\x60{}~\n\r\t") || strings.IndexFunc(raw, func(r rune) bool { return !unicode.IsPrint(r) || r != ' ' && unicode.IsSpace(r) }) >= 0 {
		return review
	}
	var steps []Step
	var step Step
	pipe := false
	rest := strings.TrimLeft(raw, " ")
	for tokens := 0; tokens < 128; tokens++ {
		op := ""
		for _, candidate := range []string{"2>/dev/null", "2>&1", ">/dev/null", "||", "&&", "|", ";"} {
			if strings.HasPrefix(rest, candidate) {
				op = candidate
				break
			}
		}
		if op != "" && strings.Contains(op, ">") {
			rest = rest[len(op):]
			if step.Name == "" || !boundary(rest) {
				return review
			}
			step.Redirects = append(step.Redirects, op)
		} else if op != "" || rest == "" {
			if step.Name == "" || !eligible(step, pipe) {
				return review
			}
			step.Next = op
			steps = append(steps, step)
			if op == "" {
				if len(steps) == 1 && len(step.Redirects) == 0 && step.Name != "cd" && step.Name != "diff" {
					return Command{Raw: raw, Name: step.Name, Args: step.Args}
				}
				return Command{Raw: raw, Name: "compound", Steps: steps}
			}
			step = Step{}
			pipe = op == "|"
			rest = rest[len(op):]
		} else {
			if len(step.Redirects) > 0 {
				return review
			}
			word := ""
			if rest[0] == '\'' || rest[0] == '"' {
				if step.Name == "" {
					return review
				}
				end := strings.IndexByte(rest[1:], rest[0])
				if end < 0 {
					return review
				}
				word, rest = rest[1:end+1], rest[end+2:]
				if !boundary(rest) {
					return review
				}
			} else {
				i := 0
				for i < len(rest) && !boundary(rest[i:]) {
					r, n := utf8.DecodeRuneInString(rest[i:])
					if !unicode.IsLetter(r) && !unicode.IsNumber(r) && !strings.ContainsRune("._/:,@%+-=", r) && !(i == 0 && (r == '!' || r == '[' || r == ']') && boundary(rest[i+n:])) {
						return review
					}
					i += n
				}
				if i == 0 {
					return review
				}
				word, rest = rest[:i], rest[i:]
				if strings.HasPrefix(rest, ">") && strings.Trim(word, "0123456789") == "" {
					return review
				}
			}
			if step.Name == "" {
				step.Name = word
			} else {
				step.Args = append(step.Args, word)
			}
		}
		rest = strings.TrimLeft(rest, " ")
	}
	return review
}

func eligible(s Step, pipe bool) bool {
	c := Command{Name: s.Name, Args: s.Args}
	for i, a := range s.Args {
		if a == "/" && s.Name == "df" {
			continue
		}
		if strings.HasPrefix(a, "/") || strings.Contains("/"+a+"/", "/../") {
			return false
		}
		if strings.ContainsAny(a, "*?[]") && !(s.Name == "[" && i == len(s.Args)-1 && a == "]") && s.Name != "grep" && s.Name != "jq" && !(s.Name == "find" && i > 0 && slices.Contains([]string{"-name", "-iname", "-path"}, s.Args[i-1])) {
			return false
		}
	}
	if c.extended(pipe) {
		return true
	}
	switch s.Name {
	case "ls", "mkdir":
		flags := "pvm"
		if s.Name == "ls" {
			flags = "1AaBbCcdFfGghikLlmnOoPpRrSsTtuUvwXx@"
		}
		for _, a := range s.Args {
			if strings.HasPrefix(a, "-") && a != "--" && !(s.Name == "ls" && a == "--color=auto") && !shortFlags(a, flags) {
				return false
			}
		}
	case "df":
		for _, a := range s.Args {
			if strings.HasPrefix(a, "-") && !shortFlags(a, "ahHiklmPT") {
				return false
			}
		}
	case "pwd":
		return len(s.Args) == 0
	case "grep", "head", "tail", "cut", "wc", "cat":
		if pipe && !c.ordinary() {
			c.Args = append(slices.Clone(c.Args), ".")
		}
	}
	// Unrecognized commands must never fall through to directScope's description.
	switch c.Name {
	case "ls", "mkdir", "touch", "df", "pwd", "du", "cat", "head", "tail", "cut", "wc", "grep", "echo", "uname", "sleep", "sw_vers", "uptime", "vm_stat", "sysctl", "system_profiler", "date":
		return c.ordinary()
	}
	return false
}

func shortFlags(a, flags string) bool {
	return strings.HasPrefix(a, "-") && len(a) > 1 && strings.Trim(a[1:], flags) == ""
}
func plain(a string) bool { return a != "" && !strings.HasPrefix(a, "-") && !secretTarget(a) }

var printRange = regexp.MustCompile(`^[1-9][0-9]*(,[1-9][0-9]*)?p$`)
var findNumber = regexp.MustCompile(`^[+-]?[0-9]+[bcwkKMGTP]?$`)
var number = regexp.MustCompile(`^-?[0-9]+([.][0-9]+)?$`)
var property = regexp.MustCompile(`^[a-zA-Z0-9_]+$`)
var jqFilter = regexp.MustCompile(`^[.][a-zA-Z0-9_.\[\] ]*( *[|] *([.][a-zA-Z0-9_.\[\] ]*|keys|length|values|type|sort|unique|reverse|first|last))*$|^(keys|length|values|type|sort|unique|reverse|first|last)$`)

func (c Command) extended(pipe bool) bool {
	args := c.Args
	flags := ""
	minFiles, maxFiles := 1, 128
	switch c.Name {
	case "cd":
		return len(args) == 1 && plain(args[0])
	case "find":
		return findQuery(args)
	case "id", "whoami", "hostname", "nproc", "free", "lscpu", "lsblk", "arch", "cal", "true":
		if len(args) == 0 {
			return true
		}
		allowed := map[string]string{"id": "ugGrn", "free": "bkmghtw", "lsblk": "afpblno", "cal": "jy"}
		return len(args) == 1 && shortFlags(args[0], allowed[c.Name])
	case "printf":
		return len(args) > 0 && !strings.HasPrefix(args[0], "-")
	case "seq":
		if len(args) < 1 || len(args) > 3 {
			return false
		}
		for _, a := range args {
			if !number.MatchString(a) {
				return false
			}
		}
		return true
	case "[", "test":
		if c.Name == "[" {
			if len(args) == 0 || args[len(args)-1] != "]" {
				return false
			}
			args = args[:len(args)-1]
		}
		if len(args) > 0 && args[0] == "!" {
			args = args[1:]
		}
		switch len(args) {
		case 1:
			return plain(args[0])
		case 2:
			return shortFlags(args[0], "efdsrwxlLnz") && len(args[0]) == 2 && plain(args[1])
		case 3:
			return slices.Contains([]string{"=", "!=", "-eq", "-ne", "-lt", "-le", "-gt", "-ge"}, args[1]) && plain(args[0]) && plain(args[2])
		}
		return false
	case "tr":
		if !pipe {
			return false
		}
		flags = "cds"
		maxFiles = 2
	case "sort":
		flags = "bdfghinMruV"
	case "uniq":
		flags = "cdiu"
		maxFiles = 1
	case "nl":
		flags = "p"
	case "rev", "tac", "afinfo", "mdls", "md5sum", "sha256sum", "cksum", "dirname":
	case "diff":
		for _, arg := range args {
			if arg == "." || strings.HasSuffix(arg, "/") || strings.HasSuffix(arg, "/.") {
				return false
			}
		}
		flags = "abBiqsuw"
		minFiles, maxFiles = 2, 2
	case "cmp":
		flags = "ls"
		minFiles, maxFiles = 2, 2
	case "comm":
		flags = "123"
		minFiles, maxFiles = 2, 2
	case "md5":
		flags = "qr"
	case "shasum":
		if len(args) >= 2 && args[0] == "-a" && slices.Contains([]string{"1", "224", "256", "384", "512"}, args[1]) {
			args = args[2:]
		}
	case "stat":
		flags = "Llx"
		if len(args) >= 2 && (args[0] == "-f" || args[0] == "-c") && !strings.HasPrefix(args[1], "-") && !secretTarget(args[1]) {
			args = args[2:]
		}
	case "file":
		flags = "biIL"
	case "tree":
		flags = "adfhls"
		minFiles = 0
		if len(args) >= 2 && args[0] == "-L" && number.MatchString(args[1]) {
			args = args[2:]
		}
	case "realpath":
		flags = "eq"
	case "readlink":
		flags = "efn"
	case "basename":
		maxFiles = 2
	case "which":
		flags = "a"
	case "sips":
		if len(args) < 3 || args[0] != "-g" {
			return false
		}
		for len(args) >= 2 && args[0] == "-g" && property.MatchString(args[1]) {
			args = args[2:]
		}
	case "sed":
		if len(args) < 2 || args[0] != "-n" || !printRange.MatchString(args[1]) {
			return false
		}
		args = args[2:]
	case "jq":
		for len(args) > 0 && shortFlags(args[0], "crsSMae") {
			args = args[1:]
		}
		if len(args) == 0 || !jqFilter.MatchString(args[0]) {
			return false
		}
		args = args[1:]
	default:
		return false
	}
	for len(args) > 0 && shortFlags(args[0], flags) {
		args = args[1:]
	}
	if pipe && minFiles == 1 && !slices.Contains([]string{"tr", "sips", "which", "basename", "dirname", "stat", "tree", "readlink", "realpath", "afinfo", "mdls"}, c.Name) {
		minFiles = 0
	}
	if len(args) < minFiles || len(args) > maxFiles {
		return false
	}
	for _, a := range args {
		if !plain(a) {
			return false
		}
	}
	return true
}

func findQuery(args []string) bool {
	for len(args) > 0 && !strings.HasPrefix(args[0], "-") && args[0] != "!" {
		if !plain(args[0]) {
			return false
		}
		args = args[1:]
	}
	for len(args) > 0 {
		op := args[0]
		args = args[1:]
		switch op {
		case "-print", "-empty", "-not", "!", "-o", "-or", "-a", "-and":
			continue
		case "-name", "-iname", "-path", "-type", "-maxdepth", "-mindepth", "-size", "-mtime", "-newer":
			if len(args) == 0 {
				return false
			}
			v := args[0]
			args = args[1:]
			switch op {
			case "-name", "-iname", "-path":
			case "-newer":
				if !plain(v) {
					return false
				}
			case "-type":
				if len(v) != 1 || !strings.Contains("bcdflps", v) {
					return false
				}
			default:
				if !findNumber.MatchString(v) {
					return false
				}
			}
		default:
			return false
		}
	}
	return true
}
