package config

import (
	"bytes"
	"strings"
	"testing"
)

func TestEditSettingPreservesLayoutAndSingleField(t *testing.T) {
	for _, test := range []struct {
		doc, path string
		value     any
		keep      []string
	}{
		{"settings: {browser: auto, listen: '127.0.0.1:1'} # remain\n", "settings.browser", nil, []string{"listen: '127.0.0.1:1'", "# remain"}},
		{"roles:\r\n  main:\r\n    thinking: low # comment\r\n", "roles.main.thinking", nil, []string{"{} # comment\r\n"}},
		{"local_speech:\n  vocabulary:\n    - 中文\n    - old\nsettings: {} # remain\n", "local_speech.vocabulary", []string{"new"}, []string{"[\"new\"]", "settings: {} # remain"}},
		{"model_providers:\n  call:\n    turn_detection:\n      type: server_vad\n    api_key: 'untouched'\n", "model_providers.call.turn_detection", map[string]string{"type": "semantic_vad"}, []string{"semantic_vad", "api_key: 'untouched'"}},
		{"settings: {}\n", "roles.feed.thinking", "enabled", []string{"settings: {}", "thinking:"}},
	} {
		after, err := EditSetting([]byte(test.doc), strings.Split(test.path, "."), test.value)
		if err != nil {
			t.Fatal(test.path, err)
		}
		for _, want := range test.keep {
			if !bytes.Contains(after, []byte(want)) {
				t.Fatalf("lost %q", want)
			}
		}
	}
}
