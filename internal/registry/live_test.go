package registry

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
	"testing/synctest"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/prompt"
)

func TestLiveRegistryPublishesCountsAndRedactsRejections(t *testing.T) {
	const secret = "credential-and-body"
	var buf bytes.Buffer
	log := slog.New(slog.NewJSONHandler(&buf, nil))
	calls := 0
	root := t.TempDir()
	s := Sources{
		Overrides: os.DirFS(root),
		Builtin:   fstest.MapFS{"prompts/test.md": {Data: []byte(secret)}},
		Instance:  fstest.MapFS{"prompts/test.md": {Data: []byte("instance")}},
		Workspace: fstest.MapFS{"prompts/test.md": {Data: []byte("workspace")}},
		Resources: testResources{"bundled": {"one/SKILL.md": {Data: []byte("instructions")}}},
		Bundled:   "bundled",
		Prompts: func() ([]prompt.Block, error) {
			calls++
			if calls == 2 {
				return nil, errors.New(secret)
			}
			digest := "original"
			if calls > 1 {
				digest = "changed"
			}
			return []prompt.Block{{ID: "other", Source: "override", Body: secret, Digest: digest}}, nil
		},
	}
	published := make(chan bool, 1)
	builds := 0
	current, stop, err := Start(t.Context(), s, func(c *Catalog, _ *Catalog) (*Catalog, error) {
		builds++
		if builds == 2 {
			return nil, errors.New(secret)
		}
		if builds == 3 {
			published <- true
		}
		return c, nil
	}, log)
	if err != nil {
		t.Fatal(err)
	}
	first := current.Load()
	if err := os.WriteFile(filepath.Join(root, "test.md"), []byte("change"), 0600); err != nil {
		stop()
		t.Fatal(err)
	}
	select {
	case <-published:
	case <-time.After(10 * time.Second):
		stop()
		t.Fatal("no reload")
	}
	stop()
	if strings.Contains(buf.String(), secret) {
		t.Fatal("logged untrusted data")
	}
	var records []struct {
		Level, Reason, Stage, Digest string
		Generation                   uint64
		Builtin, Instance, Workspace int
	}
	if err := json.Unmarshal([]byte("["+strings.ReplaceAll(strings.TrimSpace(buf.String()), "\n", ",")+"]"), &records); err != nil {
		t.Fatal(err)
	}
	if len(records) != 4 || records[1].Level != "WARN" || records[1].Stage != "load" || records[2].Level != "WARN" || records[2].Reason != "assembly_failed" {
		t.Fatal(records)
	}
	for i, c := range []*Catalog{first, current.Load()} {
		v := records[i*3]
		if v.Level != "INFO" || v.Generation != uint64(i+1) || v.Digest != c.Version() || v.Builtin != 2 || v.Instance != 2 || v.Workspace != 1 {
			t.Fatal(v)
		}
	}
}

func TestMetadataChangeDetection(t *testing.T) {
	root := t.TempDir()
	changed := changes([]tree{{os.DirFS(root), "prompts"}})
	if !changed() || changed() {
		t.Fatal("unchanged missing root")
	}
	dir := filepath.Join(root, "prompts")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "test.md")
	write := func(path, data string) {
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(path, "one")
	if !changed() || changed() {
		t.Fatal("missed creation")
	}
	info, _ := os.Stat(path)
	parent, _ := os.Stat(dir)
	other := filepath.Join(root, "other")
	write(other, "two")
	if err := os.Chtimes(other, info.ModTime(), info.ModTime()); err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(other, path); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(dir, parent.ModTime(), parent.ModTime()); err != nil {
		t.Fatal(err)
	}
	if !changed() || changed() {
		t.Fatal("missed same size and timestamp replacement")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if !changed() || changed() {
		t.Fatal("missed removal")
	}
}

func TestFullRescanWhenMetadataMatches(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		root := fstest.MapFS{"file": &fstest.MapFile{Data: []byte("old")}}
		changed := changes([]tree{{root, "."}})
		if !changed() {
			t.Fatal("missing initial scan")
		}
		root["file"].Data = []byte("new")
		time.Sleep(59 * time.Second)
		if changed() {
			t.Fatal("rescanned too early")
		}
		time.Sleep(time.Second)
		if !changed() || changed() {
			t.Fatal("missing full rescan")
		}
	})
}
