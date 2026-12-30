package redact

import (
	"strings"
	"testing"
)

func TestInlineSecrets(t *testing.T) {
	for _, s := range []string{
		`curl -H 'Authorization: Bearer HIDDEN' https://example.org`, `curl --user "login:HIDDEN" x`,
		`token=HIDDEN&action=post`, `{"password":"HIDDEN","Authorization":"Basic HIDDEN"}`,
		`api-key='HIDDEN value'`, `https://test:HIDDEN@example.org`, "-----BEGIN PRIVATE KEY-----\nHIDDEN\n-----END PRIVATE KEY-----",
	} {
		if strings.Contains(Text(s), "HIDDEN") {
			t.Error("unmasked secret")
		}
	}
	if strings.Contains(Log("see https://example.org/test?unknown=HIDDEN"), "HIDDEN") {
		t.Error("query")
	}
}

func TestProseKeepsContext(t *testing.T) {
	const prose = "可以读 token 文件吗"
	if Text(prose) != prose || strings.Contains(Text("curl --api-key HIDDEN example.org"), "HIDDEN") {
		t.Fatal("incorrect prose/option masking")
	}
}
