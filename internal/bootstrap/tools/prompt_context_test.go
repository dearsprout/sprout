package tools

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func TestPromptDescriptionsResolvePerRequestAndRegistry(t *testing.T) {
	files, err := fileexec.Open(t.TempDir(), t.TempDir(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer files.Close()
	control := processControlFunc(func(context.Context, workdata.Work, rttool.Call) (string, error) { return "{}", nil })
	first := New(nil, nil, nil, nil, nil, nil, WithWorkspaceFiles(files), WithProcessControls(control))
	second := New(nil, nil, nil, nil, nil, nil, WithWorkspaceFiles(files), WithProcessControls(control))
	work := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	ids := map[string]string{}
	for _, name := range first.Entries.Names() {
		ids[name] = first.Entries.Get(name).PromptID
	}
	overrides := map[string]string{"discovery/instructions": "request A discovery\n" + promptdata.Block("discovery/instructions"), "discovery/namespace-description": "request A namespace"}
	for name, id := range ids {
		if suffix := first.Entries.Get(name).PromptSuffixID; suffix != "" {
			overrides[suffix] = "request A description\n" + promptdata.Block(suffix)
		}
		overrides[id] = "request A description\n" + promptdata.Block(id)
	}
	ctxA := overriddenPrompts(t, overrides)
	for id := range overrides {
		overrides[id] = strings.Replace(overrides[id], "request A", "request B", 1)
	}
	ctxB := overriddenPrompts(t, overrides)
	want := func(name, prefix string) string {
		body := prefix + promptdata.Block(ids[name])
		if suffix := first.Entries.Get(name).PromptSuffixID; suffix != "" {
			body += "\n\n" + prefix + promptdata.Block(suffix)
		}
		return body
	}
	check := func(registry *Registry, ctx context.Context, prefix string) {
		for _, spec := range registry.Specs(ctx, work) {
			if _, ok := ids[spec.Name]; ok {
				if spec.Description != want(spec.Name, prefix) {
					t.Errorf("%s description not from request", spec.Name)
				}
			}
		}
	}
	check(first, ctxA, "request A description\n")
	check(second, ctxB, "request B description\n")
	check(first, t.Context(), "")
	for _, item := range first.ResearchInventory(ctxA) {
		if item.Description != want(item.Name, "request A description\n") {
			t.Fatal("research inventory ignored snapshot", item.Name)
		}
	}
	// Concurrent requests share a registry but must never mutate its cached specs.
	var wg sync.WaitGroup
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			check(first, ctxA, "request A description\n")
			check(first, ctxB, "request B description\n")
		}()
	}
	wg.Wait()
	deferred := first.DeferredSpecs(ctxA, work, []string{"file", "process"})
	for _, spec := range deferred {
		if _, ok := ids[spec.Name]; ok && !strings.HasPrefix(spec.Description, "request A") {
			t.Fatal(spec.Name)
		}
	}
	for _, c := range []struct {
		ctx    context.Context
		prefix string
	}{{ctxA, "request A"}, {ctxB, "request B"}} {
		receipt := first.Execute(c.ctx, work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"paths":["file","process"]}`, Name: discovery.LoadToolNamespace}})
		if !strings.Contains(receipt, c.prefix+" description") || !strings.Contains(receipt, c.prefix+" namespace") || strings.Contains(receipt, `"error"`) {
			t.Fatal(receipt)
		}
		if !strings.HasPrefix(first.NamespaceGuidance(c.ctx, work), c.prefix+" discovery") {
			t.Fatal("discovery did not use context")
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
