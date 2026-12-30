package registry

import (
	"context"
	"io/fs"
	"testing"
	"testing/fstest"
	"time"
)

func TestMergeSnapshotAndWatch(t *testing.T) {
	level := func(s string) fstest.MapFS { return fstest.MapFS{"prompts/p.md": {Data: []byte(s)}} }
	work := level("workspace")
	work["agents/demo.md"] = &fstest.MapFile{Data: []byte("---\nmodel_role: main\nprompts: [p]\ntools: [file.read]\n---\nDemo")}
	c, err := Load([]Level{{"builtin", level("default")}, {"instance", level("local")}, {"workspace", work}})
	if err != nil {
		t.Fatal(err)
	}
	a, _ := c.Agent("demo")
	a.Tools[0] = "file.write"
	if c.Agents()[0].Tools[0] != "file.read" {
		t.Fatal("mutable snapshot")
	}
	b, err := c.Prompts(a.Prompts)
	if err != nil || b[0].Body != "workspace" {
		t.Fatal(b, err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ticks := make(chan time.Time)
	changes := make(chan Change, 1)
	go watch(ctx, ticks, c, func() (*Catalog, error) { return Load(c.levels) }, func(ch Change) bool { changes <- ch; return true })
	work["prompts/p.md"].Data = []byte("revised")
	ticks <- time.Now()
	select {
	case ch := <-changes:
		if ch.Err != nil || ch.Catalog.Version() == c.Version() || ch.Catalog.Generation() != c.Generation()+1 {
			t.Fatal(ch)
		}
	case <-time.After(time.Second):
		t.Fatal("missed change")
	}
	if b[0].Body != "workspace" {
		t.Fatal("changed old snapshot")
	}
}

func TestAmendDisableMissingDependency(t *testing.T) {
	doc := func(body string) *fstest.MapFile { return &fstest.MapFile{Data: []byte("---\n" + body + "\n---\n")} }
	builtin := fstest.MapFS{"agents/a.md": doc("model_role: main\ntools: [file.read]")}
	overrides := fstest.MapFS{"agents/a.md": doc("amends: a\ndescription: local")}
	load := func() (*Catalog, error) { return Load([]Level{{"builtin", builtin}, {"workspace", overrides}}) }
	c, err := load()
	if err != nil {
		t.Fatal(err)
	}
	a, ok := c.Agent("a")
	if !ok || a.Description != "local" || a.Tools[0] != "file.read" {
		t.Fatal(a)
	}
	overrides["agents/a.md"] = doc("amends: a\nenabled: false")
	c, err = load()
	if err != nil || len(c.Agents()) != 0 {
		t.Fatal(err)
	}
	overrides["agents/a.md"] = doc("amends: a\nskills: [missing]")
	if _, err = load(); err == nil {
		t.Fatal("missing dependency accepted")
	}
}

// Rejected generations must not advance the published revision. Once the
// dependency is available again, the *same* revision is eligible for retry.
func TestRejectedGenerationRetried(t *testing.T) {
	ticks := make(chan time.Time, 4)
	for range cap(ticks) {
		ticks <- time.Now()
	}
	close(ticks)
	var calls, accepted int
	watch(t.Context(), ticks, &Catalog{revision: "first", generation: 1}, func() (*Catalog, error) {
		calls++
		if calls == 1 {
			return nil, fs.ErrInvalid
		}
		return &Catalog{revision: "second"}, nil
	}, func(change Change) bool {
		if change.Err != nil {
			return false
		}
		if change.Catalog.Generation() != 2 {
			t.Fatal("rejection consumed a generation")
		}
		accepted++
		return accepted == 2
	})
	if calls != 4 || accepted != 2 {
		t.Fatalf("loads=%d publication attempts=%d", calls, accepted)
	}
}

type testResources map[string]fstest.MapFS

func (r testResources) OpenRoot(directory, child string) (fs.FS, func(), error) {
	root, ok := r[directory]
	if !ok {
		return nil, nil, fs.ErrNotExist
	}
	var src fs.FS = root
	var err error
	if child != "" {
		src, err = fs.Sub(root, child)
	}
	return src, func() {}, err
}

func TestManagedConflictCannotSatisfyExplicitDependency(t *testing.T) {
	file := func(body string) *fstest.MapFile { return &fstest.MapFile{Data: []byte(body)} }
	r := testResources{
		"bundled":   {"guide/SKILL.md": file("Publisher instructions.")},
		"installed": {"guide/SKILL.md": file("Unreviewed replacement.")},
	}
	items, err := ManagedSkills(r, "bundled", "installed")
	if err != nil || len(items) != 1 || items[0].Usable() || items[0].Body != "" {
		t.Fatal("duplicate name could replace a reviewed skill", err)
	}
	levels := []Level{{Name: "workspace", FS: fstest.MapFS{"agents/test.md": file("---\nmodel_role: main\nskills: [guide]\n---\n")}}}
	if _, err = load(levels, nil, items); err == nil {
		t.Fatal("unavailable explicit dependency was accepted")
	}
	delete(r["installed"], "guide/SKILL.md")
	items, err = ManagedSkills(r, "bundled", "installed")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = load(levels, nil, items); err != nil {
		t.Fatal(err)
	}
}
