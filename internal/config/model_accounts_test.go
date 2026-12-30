package config

import (
	"bytes"
	"strings"
	"testing"
)

func TestEditProvidersPreservesBytes(t *testing.T) {
	const raw = "# 示例\r\nversion: 1\r\nmodel_providers:\r\n  first:\r\n    api_key: 'old' # 甲\r\n    protocol: responses\r\n  other: {api_key: keep} # untouched\r\n  second: {name: 测试, api_key: old, models: [{name: demo}]} # 乙\r\n# 后续\r\nsecurity: {}\r\n"
	key := "new: \"quote\" # 'value' \\"
	got, err := EditProviders([]byte(raw), nil, []string{"second", "first"}, &key)
	want := strings.Replace(raw, "'old'", "'new: \"quote\" # ''value'' \\'", 1)
	want = strings.Replace(want, "api_key: old", `api_key: "new: \"quote\" # 'value' \\"`, 1)
	if err != nil || string(got) != want {
		t.Fatal("changed unrelated bytes or invalid quoting", err)
	}
	var f FileConfig
	if err := testLoader.decodeConfig(got, &f); err != nil || f.ModelProviders["first"].APIKey != key || f.ModelProviders["second"].APIKey != key {
		t.Fatal("wrong decoded credential", err)
	}
	got, err = EditProviders(got, nil, []string{"first", "second"}, nil)
	if err != nil || string(got) != "# 示例\r\nversion: 1\r\nmodel_providers:\r\n  other: {api_key: keep} # untouched\r\n# 后续\r\nsecurity: {}\r\n" {
		t.Fatal("unrelated entry changed", err)
	}
	for _, input := range []string{"version: 1\nmodel_providers: {x: {name: test}}\n", "version: 1\nmodel_providers:\n  x:\n    name: test\n"} {
		got, err = EditProviders([]byte(input), nil, []string{"x"}, &key)
		if err != nil || testLoader.decodeConfig(got, &f) != nil || f.ModelProviders["x"].APIKey != key {
			t.Fatal("missing key not inserted", err)
		}
		got, err = EditProviders(got, nil, []string{"x"}, nil)
		f = FileConfig{}
		if err != nil || testLoader.decodeConfig(got, &f) != nil || len(f.ModelProviders) != 0 {
			t.Fatal("last entry", err)
		}
	}
	for _, input := range []string{raw, "version: 1\nmodel_providers: {}\n", "{version: 1}", "version: 1\nsettings: {}\n"} {
		p := ProviderEntry{ID: "test_text", Name: "测试: #, 'foo'", APIKey: key, BaseURL: "http://localhost:8888", Protocol: "responses", Models: []string{"org/foo", "a: b #,{}"}}
		got, err = EditProviders([]byte(input), []ProviderEntry{p}, nil, nil)
		f = FileConfig{}
		if err != nil || testLoader.decodeConfig(got, &f) != nil {
			t.Fatal("insert failed", err)
		}
		v := f.ModelProviders[p.ID]
		if v.APIKey != key || v.Name != p.Name || len(v.Models) != 2 || v.Models[1].Name != p.Models[1] {
			t.Fatal("added values changed")
		}
	}
	for _, input := range []string{strings.Replace(raw, "second: {", "second: &a {", 1), strings.Replace(raw, "api_key: old", "api_key: 'old\n    end'", 1), strings.Replace(raw, "second:", "missing:", 1)} {
		b := []byte(input)
		got, err = EditProviders(b, nil, []string{"first", "second"}, &key)
		if err == nil || got != nil || !bytes.Equal(b, []byte(input)) {
			t.Fatal("partially edited unsafe layout")
		}
	}
}
