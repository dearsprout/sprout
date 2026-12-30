package connector

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/extensions"
	"github.com/dearsprout/sprout/internal/adapters/connector/cli"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func TestCLIOptionBeforeSubcommand(t *testing.T) {
	commands := map[string]string{"repo": "repo.read", "repo delete": "repo.write", "repo list": "repo.read"}
	deny := []string{"auth login", "auth token"}
	for _, test := range []struct {
		argv   []string
		method string
		denied bool
	}{
		{[]string{"repo"}, "repo.read", false},
		{[]string{"repo", "list", "--json", "name"}, "repo.read", false},
		{[]string{"repo", "--global", "value", "delete"}, "", false},
		{[]string{"-R", "o/r", "repo", "list"}, "", false},
		{[]string{"auth", "--host", "example.org", "token"}, "", true},
		{[]string{"--debug", "auth", "--web", "login"}, "", true},
		{[]string{"repo", "list", "--search", "auth", "token"}, "repo.read", false},
	} {
		method, err := (cc.Invocation{Argv: test.argv}).MatchCLI(commands, deny)
		if method != test.method || errors.Is(err, cc.ErrPermissionDenied) != test.denied {
			t.Errorf("%q: %q %v", test.argv, method, err)
		}
	}
}

func TestCLIGitHubDeclaration(t *testing.T) {
	f, err := cli.ReadSource(t.TempDir(), "github", extensions.Connectors)
	if err != nil {
		t.Fatal(err)
	}
	pkg, o, err := parseCLI(f, "github")
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Definition.Name != "GitHub" || pkg.Executable != "gh" || len(f.Icon) == 0 || o.Login.Type != "device_code" {
		t.Fatal("expected the GitHub device-code connector and its icon")
	}
	for _, tc := range []struct {
		args   []string
		method string
		denied bool
	}{
		{[]string{"pr", "list", "--json", "title"}, "pr.read", false},
		{[]string{"pr", "merge", "1"}, "pr.write", false},
		{[]string{"auth", "token"}, "", true}, {[]string{"-R", "repo", "auth", "status", "--show-token"}, "", true},
		{[]string{"repo", "read-file", "--output", "file"}, "", false},
		{[]string{"api"}, "", false}, {[]string{"alias"}, "", false}, {[]string{"extension"}, "", false},
	} {
		method, err := (cc.Invocation{Argv: tc.args}).MatchCLI(pkg.Commands, o.Deny)
		if method != tc.method || (err != nil) != tc.denied {
			t.Errorf("%v: %s %v", tc.args, method, err)
		}
	}
}

func TestCLIManifestErrorTypes(t *testing.T) {
	for _, tc := range []struct{ manifest, name string }{
		{"unknown: true", "cliManifest"},
		{"sprout: {unknown: true}", "cliOptions"},
		{"cli: {install: {unknown: true}}", "cliInstall"},
		{"cli: {install: {platforms: {linux/amd64: {unknown: true}}}}", "cliArchive"},
	} {
		f := cli.Files{Descriptor: []byte("{}"), Manifest: []byte(tc.manifest)}
		_, _, err := parseCLI(f, "demo")
		if err == nil || !strings.Contains(err.Error(), "field unknown not found in type connector."+tc.name) {
			t.Errorf("%s: unexpected error %v", tc.name, err)
		}
	}
}

func TestCLIStrictPackage(t *testing.T) {
	files, err := cli.ReadSource(t.TempDir(), "github", extensions.Connectors)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range [][2]string{
		{"  deny: [auth, config]", "  deny: [auth, config]\n  unknown: true"},
		{"  deny: [auth, config]", "  deny: [config]"},
		{"binary: gh", "binary: ../gh"},
		{"domains: [github.com]", "domains: ['*.github.com']"},
		{"GH_CONFIG_DIR:", "GH_TOKEN:"},
		{"GH_CONFIG_DIR:", "PATH:"},
		{"type: device_code", "type: invented"},
		{"pr list: pr.read", "pr list: read"},
		{"pr list: pr.read", "pr list: null"},
		{"pr list: pr.read", "auth token: pr.read"},
		{"pr list: pr.read", "pr --list: pr.read"},
		{"pr list: pr.read", "pr list: pr.read\n  pr list: repo.write"},
	} {
		f := files
		f.Manifest = bytes.Replace(files.Manifest, []byte(test[0]), []byte(test[1]), 1)
		if _, _, err := parseCLI(f, "github"); err == nil {
			t.Error("accepted", test[1])
		}
	}
	_, opts, err := parseCLI(files, "github")
	if err != nil {
		t.Fatal(err)
	}
	// The first form is printed where the clipboard is out of reach.
	for _, first := range []string{"! First copy your one-time code: 0B1D-FA12\n", "! One-time code (0B1D-FA12) copied to clipboard\n"} {
		var code, link string
		w := cli.LoginOutput{Options: opts, Cancel: func() { t.Error("cancelled valid capture") }, Publish: func(l, c string) { link, code = l, c }}
		for _, line := range []string{first, "Open this URL to continue in your web browser: https://github.com/login/", "device\n"} {
			_, _ = w.Write([]byte(line))
		}
		if code != "0B1D-FA12" || link != "https://github.com/login/device" {
			t.Fatal(first, code, link)
		}
	}
}
