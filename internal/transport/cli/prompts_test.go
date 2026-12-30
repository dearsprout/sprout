package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestPromptsCLIExportValidateApply(t *testing.T) {
	home := t.TempDir()
	var out bytes.Buffer
	if err := runPrompts(home, []string{"list"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "overrides")); !os.IsNotExist(err) {
		t.Fatal("list generated templates")
	}
	out.Reset()
	if err := runPrompts(home, []string{"export", "session/title"}, &out); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "overrides/prompts/session/title.md")
	if out.String() != path+"\n" {
		t.Fatal(out.String())
	}
	if err := os.WriteFile(path, []byte("CLI updated title"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := runPrompts(home, []string{"validate"}, &out); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(home, "overrides/prompts/active.json")); !os.IsNotExist(err) {
		t.Fatal("validation published")
	}
	out.Reset()
	if err := runPrompts(home, []string{"apply"}, &out); err != nil {
		t.Fatal(err)
	}
	var result struct {
		Revision string `json:"revision"`
	}
	if err := json.Unmarshal(out.Bytes(), &result); err != nil || result.Revision == "" {
		t.Fatal("missing applied revision", err)
	}
	for _, args := range [][]string{{"export", "../escape"}, {"list", "extra"}, {"oops"}, {"export"}} {
		if err := runPrompts(home, args, &out); err == nil {
			t.Fatalf("accepted %v", args)
		}
	}
}
