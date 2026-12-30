package prompts

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

func TestRound37IndependentPrintfContract(t *testing.T) {
	const id = "session/goal-setup"
	base := promptdata.Block(id)
	for _, tc := range []struct{ name, body string }{
		{"escaped-original", strings.Replace(base, "%q", "%%q", 1)},
		{"added-hex", "%x " + base},
		{"indexed-argument", "%[1]s " + base},
		{"added-percent-invalid", "% " + base},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Export(dir, id); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(dir, id+".md"), []byte(tc.body), 0600); err != nil {
				t.Fatal(err)
			}
			if _, err := Apply(dir); err == nil {
				t.Fatalf("accepted changed format contract; rendered=%q", fmt.Sprintf(tc.body, "career"))
			}
		})
	}
}

// A malformed file must fail immediately instead of waiting for a FIFO writer.
func TestRound37IndependentFIFORejected(t *testing.T) {
	for _, name := range []string{"session/title.md", "manifest.json", "active.json"} {
		t.Run(name, func(t *testing.T) {
			dir := t.TempDir()
			if err := Export(dir, "session/title"); err != nil {
				t.Fatal(err)
			}
			if _, err := Apply(dir); err != nil {
				t.Fatal(err)
			}
			file := filepath.Join(dir, name)
			if err := os.Remove(file); err != nil {
				t.Fatal(err)
			}
			if err := syscall.Mkfifo(file, 0600); err != nil {
				t.Fatal(err)
			}
			result := make(chan error, 1)
			go func() {
				if name == "active.json" {
					_, err := Open(dir)
					result <- err
				} else {
					_, err := Validate(dir)
					result <- err
				}
			}()
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("nonregular prompt accepted")
				}
			case <-time.After(time.Second):
				// Unblock a regressed implementation before failing so no goroutine leaks.
				f, err := os.OpenFile(file, os.O_RDWR|syscall.O_NONBLOCK, 0600)
				if err == nil {
					f.Close()
				}
				select {
				case <-result:
				case <-time.After(time.Second):
				}
				t.Fatal("prompt file open blocked on a FIFO")
			}
		})
	}
}

func TestRecoveryFillsMissingBuiltinsAfterVerifyingSavedRevision(t *testing.T) {
	s := Defaults()
	delete(s.values, "session/title")
	delete(s.sources, "session/title")
	raw, err := json.Marshal(makeSnapshot(s.values, s.sources))
	if err != nil {
		t.Fatal(err)
	}
	got, err := Decode(raw)
	if err != nil || got.Revision() != Defaults().Revision() {
		t.Fatalf("incomplete recovery: %v", err)
	}
	var w snapshotWire
	must(t, json.Unmarshal(raw, &w))
	// The digest of the completed snapshot must not validate the original.
	w.Revision = got.Revision()
	raw, err = json.Marshal(w)
	must(t, err)
	if _, err := Decode(raw); err == nil {
		t.Fatal("verified digest only after filling missing resource")
	}
}
