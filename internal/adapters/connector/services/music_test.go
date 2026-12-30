package services

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func TestMusicCLIChecksCommandAndRejectsFileInput(t *testing.T) {
	for _, s := range []string{"/example/private.pem", "../example", "--help", "ZmFrZQ=="} {
		if _, err := musicPrivateKey(s); !errors.Is(err, cc.ErrCredentialRejected) {
			t.Fatal("accepted non-key input")
		}
	}
	args, _ := (musicArgs{Name: "周末"}).command("create_playlist")
	help := []byte("Usage: ncm-cli playlist create [options]\n  --playlistName <name>\n  --userInput <input>")
	if !musicCommandAvailable(help, args) || musicCommandAvailable([]byte("Usage: ncm-cli [command]"), args) || musicCommandAvailable(bytes.ReplaceAll(help, []byte("playlistName"), []byte("different")), args) {
		t.Fatal("unverified music command")
	}
}

func TestMusicNodeLauncher(t *testing.T) {
	home, bin := t.TempDir(), t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("PATH", bin)
	launcher := `#!/bin/sh
[ "$1" = "-p" ] && [ "$2" = "process.execPath" ] || exit 1
read -r runtime < "$HOME/current" || exit 1
echo "$runtime"
`
	write := func(path, body string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(path, []byte(body), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(filepath.Join(bin, "node"), launcher, 0700)
	current := filepath.Join(home, "current")
	for _, name := range []string{"first node", "upgraded node"} {
		node := filepath.Join(home, name)
		write(node, "#!/bin/sh\nexit 0\n", 0700)
		write(current, node+"\n", 0600)
		if got, err := resolveMusicNode(t.Context()); err != nil || got != node {
			t.Fatalf("launcher resolved %q, want %q: %v", got, node, err)
		}
	}
	for _, invalid := range []string{"relative", home, current, filepath.Join(home, "missing")} {
		write(current, invalid+"\n", 0600)
		if _, err := resolveMusicNode(t.Context()); !errors.Is(err, cc.ErrMusicRuntime) {
			t.Fatalf("invalid runtime %q: %v", invalid, err)
		}
	}
}
