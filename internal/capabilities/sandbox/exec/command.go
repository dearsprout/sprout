package exec

import (
	"strings"
	"unicode/utf8"
)

const (
	MaxCommandBytes = 32 << 10
	MaxWorkdirBytes = 4 << 10
)

// Only a fully recognized, ordinary literal argv is eligible for direct
// dispatch. Everything else preserves the exact source for review and Bash.
type Command struct {
	Workdir string
	Raw     string
	Name    string
	Args    []string
	Steps   []Step
}

// ParseInvocation applies the same sensitive-component review to workdir
// as to explicit path arguments, including on the pre-dispatch recheck.
func ParseInvocation(raw, workdir string) (Command, error) {
	c, err := ParseCommand(raw)
	if err != nil {
		return Command{}, err
	}
	if len(workdir) > MaxWorkdirBytes || !utf8.ValidString(workdir) || strings.ContainsAny(workdir, "\x00\r\n\t") {
		return Command{}, ErrInvalid
	}
	if workdir != "" && secretTarget(workdir) {
		c = Command{Raw: raw}
	}
	c.Workdir = workdir
	return c, nil
}

func ParseCommand(raw string) (Command, error) {
	if len(raw) > MaxCommandBytes || strings.TrimSpace(raw) == "" || strings.ContainsRune(raw, 0) || !utf8.ValidString(raw) {
		return Command{}, ErrInvalid
	}
	return parseLiteral(raw), nil
}

func (c Command) Automatic() bool { return c.Name != "" }

// CanWriteHome applies to a command after authorization.
func (c Command) CanWriteHome() bool {
	for _, step := range c.Steps {
		if step.Name == "mkdir" || step.Name == "touch" {
			return true
		}
	}
	return !c.Automatic() || c.Name == "mkdir" || c.Name == "touch"
}

func (c Command) SystemQuery() bool {
	switch c.Name {
	case "sw_vers", "uptime", "vm_stat", "sysctl", "system_profiler", "date":
		return true
	}
	return false
}

// Accept queries only. In particular, sysctl may apply settings from a
// file even without an assignment and date accepts positional setters.
func (c Command) ordinary() bool {
	if c.Name == "sw_vers" || c.Name == "uptime" || c.Name == "vm_stat" {
		return len(c.Args) == 0
	}
	if !c.SystemQuery() {
		return c.ordinaryWorkspace()
	}
	for _, a := range c.Args {
		switch c.Name {
		case "sysctl":
			if strings.HasPrefix(a, "-") {
				if strings.Trim(a, "-nq") != "" {
					return false
				}
			} else if strings.ContainsAny(a, "=/:") || !(strings.HasPrefix(a, "hw.") || strings.HasPrefix(a, "machdep.cpu.") || strings.HasPrefix(a, "vm.") || a == "kern.osversion" || a == "kern.boottime" || a == "kern.osrelease" || a == "kern.version") {
				return false
			}
		case "system_profiler":
			if a != "SPMemoryDataType" && a != "SPHardwareDataType" && a != "SPSoftwareDataType" && a != "-json" && a != "-xml" && a != "-listDataTypes" && a != "-detailLevel" && a != "mini" && a != "basic" && a != "full" {
				return false
			}
		case "date":
			if a != "-u" && a != "-R" && !strings.HasPrefix(a, "+") {
				return false
			}
		}
	}
	return true
}
