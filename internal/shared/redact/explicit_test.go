package redact

import (
	"strings"
	"testing"
)

func TestExplicitStream(t *testing.T) {
	for _, v := range []string{"-----BEGIN OPENSSH PRIVATE KEY-----\nabc\n-----END OPENSSH PRIVATE KEY-----", "Bearer a123xyz", "Basic dGVzdDEyMzQ=", "sk-1234567890abcdef", "ghp_0123456789abcdef", "gho_0123456789abcdef", "ghu_0123456789abcdef", "ghs_0123456789abcdef", "ghr_0123456789abcdef", "github_pat_0123456789abcdef", "AKIA" + "1234567890ABCDEF", "ASIA1234567890ABCDEF", "AIza" + strings.Repeat("z", 35), "xoxb-1234567890-01234", "eyJzdWIiOiIxMjMifQ.e30.abcDEF12345", "glpat-1234567890abc", "npm_1234567890abcdef", "hf_1234567890abcdef", "https://user:pass@example.test/path"} {
		if got := Text(v); got == v || !strings.Contains(got, "[redacted]") {
			t.Fatalf("missed %s", v)
		}
		for i := 0; i <= len(v); i++ {
			var s Stream
			got := string(s.Push([]byte(v[:i]), false)) + string(s.Push([]byte(v[i:]), true))
			if got != Explicit(v) {
				t.Fatalf("split %d: %q", i, got)
			}
		}
	}
	for _, v := range []string{"token = foo()", "0123456789abcdef", "3f9c5d60-a3cb-172d-6c63-e291222299af", "data:image/png;base64,iVBORw0KGgoAAAANSUhEUgAAA", "807ca2756", strings.Repeat("a", 64)} {
		if Explicit(v) != v || Text(v) != v || Log(v) != v {
			t.Errorf("false positive %q", v)
		}
	}
	if string(JSON([]byte(`{"summary":"ghp\u005f1234567890abcdef","data":9007199254740993}`))) != `{"data":9007199254740993,"summary":"[redacted]"}` {
		t.Fatal("escaped watcher data")
	}
}
