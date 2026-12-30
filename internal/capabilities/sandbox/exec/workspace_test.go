package exec

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestAutomaticCommandOperands(t *testing.T) {
	for _, raw := range []string{"df -h /", "echo token", "ls -la .", "uname -a", "mkdir -p folder", "touch notes", "grep token README.md", "cat src/file.go", "sleep 2", "head -n 10 rows"} {
		cmd, err := ParseCommand(raw)
		if err != nil || !cmd.Automatic() {
			t.Errorf("ordinary %q", raw)
		}
	}
	for _, raw := range []string{"cat .ENV.local", "cat secrets.json", "cat SHADOW", "cat credentials.yml", "cat .ssh/id_ed25519", "cat a/id_rsa.pub", "ls .aws", "cat service-account.key", "touch -r Key.PEM target", "grep -nf client.p12 file", "grep -r text .", "cat dir/token-cache.json", "cat passwd.bak", "cat acCeSS_keY.txt", "cat PRIVATE-Key", "cat log a/证书.cer", "cat 密钥", "cat 令牌", "cat .netrc", "tail -f other", "cat", "head -n 10", "sleep infinity", "cat user.PFX", "cat team.keystore", "cat .envrc", "cut -c 1 .git-credentials"} {
		cmd, err := ParseCommand(raw)
		if err != nil || cmd.Automatic() || cmd.Operation() == "" {
			t.Errorf("expected confirmation for %q: %v", raw, err)
		}
	}
	for _, target := range []string{"a/*", "?", "[abc]", "{}", ""} {
		if !secretTarget(target) {
			t.Errorf("unknown target %q", target)
		}
	}
	for _, raw := range []string{"cat *.log", "cat /etc/shadow", "rm file", "cat ../file", "curl URL", "cat x | sh",
		"cat browser/token.json", "touch memory/secret.key", "echo x > USER.md", "mv memory/a memory/b", "rm browser/shot"} {
		if c, err := ParseCommand(raw); err != nil || c.Automatic() {
			t.Errorf("invalid command allowed: %q", raw)
		}
	}
}

func TestReviewPreservesSource(t *testing.T) {
	for _, raw := range []string{"date 02121400", "sysctl -w x=1", "sysctl hw.memsize=2", "ls /opt", "du -sh ~", "ls 'a b", "echo hi > out", "mkdir /tmp/a", "touch ../a", "ps aux | head", "sh -c date", "custom_program", "echo hi\nls", "rm example", "curl https://example.org"} {
		c, err := ParseCommand(raw)
		if err != nil || c.Automatic() || c.Raw != raw || c.Operation() == "" {
			t.Fatal(raw, c, err)
		}
	}
	for _, raw := range []string{"", "  ", "abc\x00", "ls \xff"} {
		if _, err := ParseCommand(raw); err == nil {
			t.Fatal("invalid input accepted")
		}
	}
	for _, raw := range []string{"curl -H 'Authorization: Bearer HIDDEN' https://example.org", "TOKEN=HIDDEN demo", "cat password=HIDDEN", "curl --api-key HIDDEN"} {
		c, _ := ParseCommand(raw)
		if strings.Contains(c.Operation(), "HIDDEN") {
			t.Fatal("credential leaked")
		}
	}
}

func TestInvocationByteLimits(t *testing.T) {
	raw := "echo " + strings.Repeat("字", 10921)
	dir := strings.Repeat("d", 4096)
	got, err := ParseInvocation(raw, dir)
	if len(raw) != 32768 || err != nil || got.Raw != raw || got.Workdir != dir {
		t.Fatal("boundary invocation changed", err)
	}
	if _, err := ParseInvocation(raw+"x", dir); err == nil {
		t.Fatal("accepted 32769 command bytes")
	}
	if _, err := ParseInvocation(raw, dir+"x"); err == nil {
		t.Fatal("accepted 4097 workdir bytes")
	}
}

func TestWorkdirReview(t *testing.T) {
	c, err := ParseInvocation("cat file", "workspace/keys")
	if err != nil || c.Automatic() || !strings.Contains(c.Operation(), "workspace/keys") {
		t.Fatal(c, err)
	}
	c, err = ParseInvocation("cat file", "workspace/notes")
	if err != nil || !c.Automatic() || !strings.Contains(c.Operation(), "workspace/notes") {
		t.Fatal(c, err)
	}
}

func TestReviewShowsCommandAndWorkdirOnly(t *testing.T) {
	for _, tc := range []struct {
		command, dir, base string
	}{
		{"cp -n apps/demo/index.html workspace/backup.html && cmp apps/demo/index.html workspace/backup.html", "", "助理主目录"},
		{"mv 'draft one' ../tmp/copy", "workspace", "助理主目录/workspace"},
		{"cp file /tmp/copy", "tmp", "助理主目录/tmp"},
		{"cp file ~/copy", "/home/assistant/workspace", "/home/assistant/workspace"},
		{"python3 - <<'PY'\nopen('workspace/a.svg','w').write('<g></g></svg>')\nPY", "", "助理主目录"},
	} {
		cmd, err := ParseInvocation(tc.command, tc.dir)
		var op map[string]string
		if err != nil || cmd.Automatic() || json.Unmarshal([]byte(cmd.Operation()), &op) != nil || len(op) != 3 || op["工作目录"] != tc.base || op["命令原文"] != tc.command || op["执行方式"] == "" {
			t.Fatal(cmd, op, err)
		}
	}
}
