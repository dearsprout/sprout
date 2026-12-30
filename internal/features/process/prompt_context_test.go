package process

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

func TestBackgroundNoteUsesCapturedPromptContext(t *testing.T) {
	id := "process/background-note"
	ctxA := overriddenPrompts(t, map[string]string{id: "instance A: " + promptdata.Block(id)})
	ctxB := overriddenPrompts(t, map[string]string{id: "instance B: " + promptdata.Block(id)})
	elapsed := 4321
	result := execcontract.Result{SessionID: "p", Status: "running", BackgroundedAfterMS: &elapsed}
	for _, c := range []struct {
		ctx    context.Context
		prefix string
	}{{ctxA, "instance A: "}, {ctxB, "instance B: "}, {t.Context(), ""}, {ctxA, "instance A: "}} {
		raw, err := ModelExecReply(c.ctx, result)
		if err != nil {
			t.Fatal(err)
		}
		var reply map[string]any
		if err = json.Unmarshal([]byte(raw), &reply); err != nil {
			t.Fatal(err)
		}
		want := c.prefix + strings.NewReplacer("{elapsed_ms}", "4321", "{limit_ms}", "120000").Replace(promptdata.Block(id))
		if reply["note"] != want {
			t.Fatalf("wrong prompt: %v", reply["note"])
		}
	}
}

func overriddenPrompts(t *testing.T, overrides map[string]string) context.Context {
	t.Helper()
	root := t.TempDir()
	manifest := prompt.Manifest{Version: 1}
	hash := func(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }
	for id, body := range overrides {
		filename := filepath.Join(root, id+".md")
		if err := os.MkdirAll(filepath.Dir(filename), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filename, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
		manifest.Files = append(manifest.Files, prompt.File{ID: id, BaseSHA256: hash(promptdata.Block(id)), SHA256: hash(body)})
	}
	data, err := json.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "manifest.json"), data, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := prompt.Apply(root); err != nil {
		t.Fatal(err)
	}
	catalog, err := prompt.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	snapshot, err := catalog.Reload()
	if err != nil {
		t.Fatal(err)
	}
	return prompt.WithSnapshot(t.Context(), snapshot)
}
