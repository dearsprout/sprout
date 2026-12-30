package exec

import (
	"runtime"
	"strings"
	"testing"
)

func TestCommandReviewScope(t *testing.T) {
	for want, commands := range map[string][]string{
		"workspace": {
			"df /", "df -h /", "du -sh .", "du -hd 1 workspace",
			"du -d2 dir", "ls -lah", "ls -1 .",
			"pwd", "uname -a", "echo ok", "wc -lc file", "cat -n file",
			"head -n 10 file", "tail -c100 file", "head -10 file", "tail -20 file", "tail -- file",
			"grep -C2 text file", "cut -d: -f1,3-4 file",
			"mkdir dir", "mkdir -p notes/sub", "touch file", "touch -r original copy", "sleep 3", "sleep 0.1", "ls -la .", "ls --color=auto", "echo -- hello",
			"grep -f patterns file", "grep -e needle file",
		},
		"shell": {
			"du -sh ~", "du -hd 1 ~", "du -h -d 1 ~", "grep -rin text dir",
			"touch -r/outside file", "touch -r../outside file", "grep -f - file", "grep -f/outside file",
			"sleep infinity", "wc --files0-from=-", "grep -e needle", "tail -f file", "tail -F file",
			"tail -qF file", "tail -n2f file", "tail --follow=name file", "tail -2f file",
			"tail +2f file", "tail file -f", "tail -n -f file",
			"cat", "cat file -", "cat -- -", "grep -f patterns", "touch -r original", "wc -l", "head -n 10", "tail -", "grep text",
			"cut -d: -f1", "du --files0-from=-", "uname -S name",
			"du -hd foo dir", "du -L .",
		},
	} {
		for _, input := range commands {
			cmd, err := ParseCommand(input)
			scope, _ := cmd.Review()
			if err != nil || scope != want {
				t.Errorf("%q: scope = %v, err = %v, want %v", input, scope, err, want)
			}
		}
	}
	for _, input := range []string{"stat --files0-from=file", "du -ah ~", "cat ../outside", "ls > file"} {
		if cmd, err := ParseCommand(input); err != nil || cmd.Automatic() {
			t.Errorf("expanded command surface: %q", input)
		}
	}
}

func TestWorkspaceDescription(t *testing.T) {
	for input, want := range map[string]string{
		"cat -bn notes.md 会议纪要.md":                      "read file notes.md, 会议纪要.md",
		"cat -- -notes --report":                        "read file -notes, --report",
		"head -qn 20 a b":                               "read file a, b",
		"tail -c100 app.log":                            "read file app.log",
		"tail -- -f file":                               "read file -f, file",
		"cut -sd , -f1,3 data.csv":                      "read file data.csv",
		"grep -rin text dir":                            "search in dir",
		"grep -C2 -m 1 预算 会议纪要.md":                      "search in 会议纪要.md",
		"grep -ie secret -eother a b":                   "search in a, b",
		"grep -inf .env -f patterns -e term -- -file b": "search in .env, patterns, -file, b",
		"grep -- -needle -data":                         "search in -data",
		"wc -lw a b":                                    "count lines of a, b",
		"ls":                                            "list folder .",
		"ls -la -- -a 中文":                               "list folder -a, 中文",
		"ls --color=auto user your_files":               "list folder user, your_files",
		"du -hd 1":                                      "measure size of .",
		"du -d2 dir":                                    "measure size of dir",
		"mkdir -pm 755 -- -notes 资料":                    "create folder -notes, 资料",
		"touch -cr .ssh/config out 副本":                  "create empty file .ssh/config, out, 副本",
		"touch -t 12010100 file":                        "create empty file file",
		"pwd":                                           "print current folder",
		"uname -a":                                      "print system version",
		"echo .env secret":                              "print text",
		"sleep 0.2":                                     "wait",
		"df -h /":                                       "print free disk space",
	} {
		t.Run(input, func(t *testing.T) {
			cmd, err := ParseCommand(input)
			cmd.Name, cmd.Args = strings.Fields(input)[0], strings.Fields(input)[1:]
			scope, got := cmd.directScope()
			if err != nil || scope != "workspace" || got != want {
				t.Fatalf("scope=%q description=%q err=%v, want %q", scope, got, err, want)
			}
		})
	}
}

func TestListFormatOption(t *testing.T) {
	input := "ls -lD %Y .env"
	if runtime.GOOS == "linux" {
		input = "ls -lD -I backup --sort size .env"
	}
	cmd, err := ParseCommand(input)
	cmd.Name, cmd.Args = strings.Fields(input)[0], strings.Fields(input)[1:]
	scope, description := cmd.directScope()
	if err != nil || scope != "workspace" || description != "list folder .env" {
		t.Fatal(scope, description, err)
	}
}
