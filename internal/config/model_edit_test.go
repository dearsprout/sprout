package config

import (
	"strings"
	"testing"
)

func TestEditModelRejectsSharedOrAmbiguousValues(t *testing.T) {
	for _, raw := range []string{
		"roles:\n  main: &shared {provider: a, model: old}\n  summary: *shared\n",
		"roles:\n  main: {provider: a, model: 'old\n    continued'}\n",
		"roles:\r  main: {provider: a, model: old}\r",
	} {
		if _, err := EditModel([]byte(raw), "main", "b", "next"); err == nil {
			t.Fatal("unsafe layout accepted")
		}
	}
}

func TestEditModelPreservesUnrelatedBytes(t *testing.T) {
	const head = "# 服务配置\r\nversion: 1\r\nsecrets: {token: 'unchanged'}\r\nroles:\r\n"
	const tail = "  summary: {provider: a, model: old, timeout: 30s}\r\nsecurity: {} # 保留\r\n"
	for _, tc := range []struct{ before, after string }{
		{"  main: {provider: a, model: old, thinking: enabled} # 注释", "  main: {provider: b, model: next} # 注释"},
		{"  main: {thinking: enabled, provider: 'a', model: \"old\"}", "  main: {provider: 'b', model: \"next\"}"},
		{"  main: {model: 中文, thinking: disabled, timeout: 5s, provider: a}", "  main: {model: next, timeout: 5s, provider: b}"},
		{"  main:\r\n    provider: a  # 保留\r\n    model: old\r\n    thinking: disabled\r\n    timeout: 5s", "  main:\r\n    provider: b  # 保留\r\n    model: next\r\n    timeout: 5s"},
	} {
		raw := head + tc.before + "\r\n" + tail
		got, err := EditModel([]byte(raw), "main", "b", "next", "thinking")
		if err != nil || string(got) != head+tc.after+"\r\n"+tail {
			t.Fatalf("unexpected bytes %q %v", got, err)
		}
	}
	input := []byte(head + tail)
	b, err := EditModel(input, "browser", "b", "x, other: fake # suffix")
	if err != nil || !strings.HasSuffix(string(b), tail) {
		t.Fatal(string(b), err)
	}
	var f FileConfig
	if err := testLoader.decodeConfig(b, &f); err != nil || f.Roles["browser"].Model != "x, other: fake # suffix" {
		t.Fatal(string(b), err)
	}
}
