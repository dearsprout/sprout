package config

import (
	"strings"
	"testing"
)

func TestRoleInheritance(t *testing.T) {
	c := Config{Runtimes: map[string]Runtime{"one": {Type: "codex"}, "two": {Type: "codex"}}, Models: ModelConfiguration{
		Main: TextSelection{Provider: "local", Model: "m"}, Background: TextSelection{Provider: "local", Model: "b"}, Summary: TextSelection{Provider: "local", Model: "s"}}}
	for name := range parents {
		if c.ResolveRole(name) != (Role{}) {
			t.Fatal("changed defaults", name)
		}
	}
	c.Roles = map[string]Role{"main": {Runtime: "one", Model: "model", Thinking: "low"}, "background": {Thinking: "high"}, "feed": {Model: "edit"}, "summary": {Runtime: "builtin"}, "browser": {Runtime: "two", Model: "vision"}}
	if err := c.validateRuntimes(); err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]Role{"main": {"", "one", "model", "low"}, "background": {"", "one", "model", "high"}, "feed": {"", "one", "edit", "high"}, "organize": {"", "one", "model", "high"}, "summary": {Runtime: "builtin"}, "browser": {"", "two", "vision", ""}} {
		if got := c.ResolveRole(name); got != want {
			t.Fatal(name, got, want)
		}
	}
	c.Roles["background"] = Role{Runtime: "builtin", Provider: "other", Model: "custom"}
	if c.ResolveRole("organize") != (Role{}) || c.BuiltinRole("organize").Model != "b" || c.BuiltinRole("background").Provider != "other" || c.BuiltinRole("summary").Model != "s" {
		t.Fatal("built-in overrides propagated")
	}
}

func TestRuntimeDiagnostics(t *testing.T) {
	for raw, want := range map[string]string{
		"runtimes: {builtin: {type: codex}}":                          "runtimes.builtin",
		"runtimes: {a: {type: unsupported}}":                          "runtimes.a.type",
		"runtimes: {a: {type: codex, path: ./bin}}":                   "runtimes.a.path",
		"roles: {image: {runtime: missing}}":                          "roles.image.runtime",
		"roles: {image: {runtime: a, model: text}}":                   "roles.image",
		"roles: {image: {runtime: a, thinking: low}}":                 "roles.image",
		"runtimes: {x: {type: qoder}}\nroles: {image: {runtime: x}}":  "roles.image.runtime",
		"roles: {unknown: {}}":                                        "roles.unknown",
		"roles: {main: {runtime: unknown}}":                           "roles.main.runtime",
		"roles: {main: {runtime: a, model: x/y}}":                     "roles.main.model",
		"roles: {main: {runtime: a, model: m, thinking: enabled}}":    "roles.main.thinking",
		"roles: {feed: {thinking: high}}":                             "roles.feed.thinking",
		"roles: {main: {runtime: a}, background: {runtime: builtin}}": "roles.main.model",
		"roles: {main: {runtime: a, model: x, think: abc}}":           "roles.main.think",
	} {
		var file FileConfig
		if !strings.HasPrefix(raw, "runtimes:") {
			raw = "runtimes: {a: {type: codex}}\n" + raw
		}
		err := (Loader{}).decodeConfig([]byte("version: 1\n"+raw), &file)
		if err == nil {
			cfg := Config{Runtimes: file.Runtimes}
			err = cfg.resolveSelections(file.Roles)
		} else {
			err = configError(err, "invalid")
		}
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s got %v", want, err)
		}
	}
}

func TestEditAssignment(t *testing.T) {
	for _, raw := range []string{
		"# keep\r\nversion: 1\r\nroles:\r\n  main:\r\n    runtime: builtin\r\n    thinking: enabled\r\n  feed: {} # keep\r\n",
		"# keep\n{version: 1,roles: {main: {}, feed: {}}, runtimes: {}} # keep\n",
	} {
		choice := Role{Runtime: "qoder", Model: "group/model, other: value", Thinking: "low"}
		out, err := EditAssignment([]byte(raw), "main", choice, "qoder", false)
		if err != nil || strings.Count(string(out), "# keep") != 2 || !strings.Contains(string(out), "feed: {}") {
			t.Fatal(err, string(out))
		}
		if _, err = EditAssignment(out, "main", choice, "qoder", false); err == nil {
			t.Fatal("overwrote an existing driver")
		}
		out, err = EditModel(out, "main", "local", "first")
		var f FileConfig
		if err != nil || testLoader.decodeConfig(out, &f) != nil || f.Roles["main"].Runtime != choice.Runtime || f.Roles["main"].Model != choice.Model || f.Roles["main"].Builtin.Model != "first" {
			t.Fatal(err, string(out))
		}
		out, err = EditAssignment(out, "main", Role{}, "", false)
		f = FileConfig{}
		if err != nil || testLoader.decodeConfig(out, &f) != nil || f.Roles["main"].Model != "first" || f.Roles["main"].Runtime != "" || f.Runtimes["qoder"].Type != "qoder" {
			t.Fatal(err, string(out))
		}
	}
}
