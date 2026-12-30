//go:build linux || darwin

package host

import (
	"os"
	"path/filepath"
	"testing"
)

func TestCredentialMaskScan(t *testing.T) {
	root := t.TempDir()
	cfg := Config{UserHome: root, AssistantHome: filepath.Join(root, "assistant"), Instance: filepath.Join(root, "instance")}
	for _, name := range []string{"assistant/.env", "assistant/.env.sample", "assistant/.config/op/login", ".qoder-test/a", "dir/id_rsa", "dir/key.P12", "dir/readme", "dir/site-packages/certifi/cacert.pem"} {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte("fake"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	masks, err := credentialMasks(t.Context(), cfg, true)
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{"assistant/.env": true, "assistant/.config/op": true, ".qoder-test": true, "dir/id_rsa": true, "dir/key.P12": true}
	for _, m := range masks {
		rel, _ := filepath.Rel(root, m.path)
		if !want[rel] {
			t.Errorf("unexpected mask %s", rel)
		}
		delete(want, rel)
	}
	if len(want) != 0 {
		t.Fatal(want)
	}
}
