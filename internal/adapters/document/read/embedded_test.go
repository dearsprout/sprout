package read

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

func TestExtractVerifiesPrivateExecutableAndCleansOldVersion(t *testing.T) {
	home := t.TempDir()
	install := func(body string) string {
		t.Helper()
		path, err := extract(home, body, fmt.Sprintf("%x", sha256.Sum256([]byte(body))))
		if err != nil {
			t.Fatal(err)
		}
		return path
	}
	path := install("original")
	if err := os.WriteFile(path, []byte("tamper"), 0700); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(install("original")); err != nil || string(data) != "original" {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0755); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(install("original")); err != nil || st.Mode() != 0700 {
		t.Fatal(err)
	}
	if _, err := extract(home, "different", fmt.Sprintf("%x", sha256.Sum256([]byte("expected")))); err == nil {
		t.Fatal("accepted mismatched content")
	}
	install("new")
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("old version left behind: %v", err)
	}
	other := t.TempDir()
	if err := os.Symlink(home, filepath.Join(other, "document-reader")); err != nil {
		t.Fatal(err)
	}
	if _, err := extract(other, "x", fmt.Sprintf("%x", sha256.Sum256([]byte("x")))); err == nil {
		t.Fatal("followed symlink")
	}
}
