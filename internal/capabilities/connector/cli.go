package connector

import (
	"context"
	"io"
	"slices"
	"strings"
	"unicode/utf8"
)

// CLIProcess is an internal launch request. Neither executable paths nor
// environment variables come from a tool call.
type CLIProcess struct {
	Program, Home, AssistantHome string
	Argv, Env                    []string
	Stdin                        io.Reader
	Stdout, Stderr               io.Writer
}

type CLIRunner func(context.Context, CLIProcess) (int, error)

// MatchCLI compares words, never joined user input. Only deny rules can
// look past options. An ambiguous invocation cannot acquire a read grant.
func (in Invocation) MatchCLI(commands map[string]string, deny []string) (string, error) {
	argv := in.Argv
	if len(argv) == 0 || len(argv) > 256 || argv[0] == "" {
		return "", ErrInvalidInvocation
	}
	size := 0
	for _, v := range argv {
		size += len(v) + 1
		if size > 12<<10 || !utf8.ValidString(v) || strings.ContainsRune(v, 0) {
			return "", ErrInvalidInvocation
		}
	}
	for _, prefix := range deny {
		words := strings.Split(prefix, " ")
		for i := range argv {
			if i > 0 && !strings.HasPrefix(argv[0], "-") {
				break
			}
			if deniedCLI(argv[i:], words) {
				return "", ErrPermissionDenied
			}
		}
	}
	var method string
	longest, ambiguous := 0, 0
	for key, id := range commands {
		words := strings.Split(key, " ")
		n := 0
		for n < len(words) && n < len(argv) && argv[n] == words[n] {
			n++
		}
		if n == len(words) && n > longest {
			longest, method = len(words), id
		} else if n < len(words) && n < len(argv) && strings.HasPrefix(argv[n], "-") {
			// A flag before a more specific verb must never fall back to
			// a shorter (possibly read-only) grant.
			ambiguous = max(ambiguous, n)
		}
	}
	if ambiguous >= longest {
		return "", nil
	}
	return method, nil
}

// Only a prohibition may span options and their unknown values. A command
// with unrelated positional words before an option is not this prefix.
func deniedCLI(argv, words []string) bool {
	for _, word := range words {
		if len(argv) == 0 {
			return false
		}
		if strings.HasPrefix(argv[0], "-") {
			i := slices.Index(argv, word)
			if i < 0 {
				return false
			}
			argv = argv[i:]
		}
		if argv[0] != word {
			return false
		}
		argv = argv[1:]
	}
	return true
}
