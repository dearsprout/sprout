package skill

import (
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"
)

// Place replacement precisely after the caller's Stat. A bounded read length
// does not help if opening a replacement FIFO blocks the global writer lease.
func TestResearchResourceOpenRejectsReplacementFIFO(t *testing.T) {
	c, _, dir := resourceResearchFixture(t, "reference")
	item, err := c.find("private-guide")
	if err != nil {
		t.Fatal(err)
	}
	source, closeSource, err := item.resourceFS()
	if err != nil {
		t.Fatal(err)
	}
	defer closeSource()
	info, err := fs.Stat(source, "notes.md")
	if err != nil || !info.Mode().IsRegular() {
		t.Fatal("missing original regular file", err)
	}
	name := filepath.Join(dir, "notes.md")
	if err = os.Remove(name); err != nil {
		t.Fatal(err)
	}
	if err = syscall.Mkfifo(name, 0600); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		f, e := source.Open("notes.md")
		if f != nil {
			f.Close()
		}
		done <- e
	}()
	select {
	case err = <-done:
		if err == nil {
			t.Fatal("replacement non-regular descriptor accepted")
		}
	case <-time.After(400 * time.Millisecond):
		// Unblock the old implementation before failing, leaving no test goroutine.
		writer, e := os.OpenFile(name, os.O_WRONLY|syscall.O_NONBLOCK, 0)
		if e == nil {
			writer.Close()
		}
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("blocked FIFO reader failed to clean up")
		}
		t.Fatal("regular-to-FIFO replacement blocked source.Open")
	}
}
