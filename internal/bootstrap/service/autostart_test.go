package service

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/config"
)

func TestUserServiceOwnershipAndCommands(t *testing.T) {
	for _, platform := range []string{"darwin", "linux"} {
		t.Run(platform, func(t *testing.T) {
			root := t.TempDir()
			t.Setenv("HOME", root)
			t.Setenv("SPROUT_HOME", filepath.Join(root, "state & test"))
			t.Setenv("SPROUT_CACHE_DIR", filepath.Join(root, "cache"))
			t.Setenv("SPROUT_WORKSPACE_DIR", filepath.Join(root, "workspace"))
			t.Setenv("SPROUT_LISTEN", "127.0.0.1:0")
			t.Setenv("SPROUT_SECRETS", "do-not-copy")
			var commands []string
			loaded := false
			m := serviceManager{platform: platform, home: os.Getenv("SPROUT_HOME"), path: filepath.Join(root, "sprout.plist"), domain: "gui/100", run: func(_ context.Context, cmd string, args ...string) error {
				commands = append(commands, cmd+" "+strings.Join(args, " "))
				if args[0] == "print" && !loaded {
					return errors.New("absent")
				}
				return nil
			}}
			cfg := config.Config{Home: m.home, ConfigPath: filepath.Join(m.home, "config.yaml")}
			ctx := t.Context()
			binary := filepath.Join(root, "a b%$&", "sprout")
			if err := os.WriteFile(m.path, []byte("unrelated"), 0600); err != nil {
				t.Fatal(err)
			}
			for _, enable := range []bool{true, false} {
				if err := m.configure(ctx, enable, cfg, binary); err == nil {
					t.Fatal("claimed an unrelated file")
				}
			}
			if b, _ := os.ReadFile(m.path); string(b) != "unrelated" || len(commands) != 0 {
				t.Fatal("modified unrelated task")
			}
			if err := os.Remove(m.path); err != nil {
				t.Fatal(err)
			}
			if err := m.configure(ctx, true, cfg, binary); err != nil {
				t.Fatal(err)
			}
			if ok, err := m.Owned(); err != nil || !ok {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(m.path)
			if err != nil {
				t.Fatal(err)
			}
			body := string(raw)
			if strings.Contains(body, "do-not-copy") || !strings.Contains(body, "SPROUT_MANAGED") {
				t.Fatal("incorrect service environment")
			}
			if platform == "darwin" {
				if !strings.Contains(body, "<key>SuccessfulExit</key><false/>") {
					t.Fatal("must only restart after failure")
				}
				if runtime.GOOS == "darwin" {
					if b, e := exec.Command("/usr/bin/plutil", "-lint", m.path).CombinedOutput(); e != nil {
						t.Fatalf("plist: %s", b)
					}
				}
			} else if !strings.Contains(body, "Restart=on-failure") || !strings.Contains(body, "a b%%$&") {
				t.Fatal(body)
			}
			if err = m.start(ctx); err != nil {
				t.Fatal(err)
			}
			loaded = true
			if err = m.start(ctx); err != nil {
				t.Fatal(err)
			}
			if err = m.Detach(ctx, binary, "update", "--operation", "example"); err != nil {
				t.Fatal(err)
			}
			if err = m.configure(ctx, false, cfg, binary); err != nil {
				t.Fatal(err)
			}
			if _, err = os.Lstat(m.path); !os.IsNotExist(err) {
				t.Fatal(err)
			}
			want := []string{"bootstrap gui/100", "kickstart gui/100/", "submit -l ", "bootout gui/100/"}
			if platform == "linux" {
				want = []string{"systemctl --user enable", "systemctl --user start", "systemd-run --user --collect", "systemctl --user disable --now"}
			}
			for _, needle := range want {
				if !strings.Contains(strings.Join(commands, "\n"), needle) {
					t.Fatal(commands)
				}
			}
		})
	}
}

func TestSystemdWithoutSession(t *testing.T) {
	m := serviceManager{platform: "linux", path: filepath.Join(t.TempDir(), unitName), run: func(context.Context, string, ...string) error { return errors.New("offline") }}
	if err := m.configure(t.Context(), true, config.Config{}, ""); err == nil || !strings.Contains(err.Error(), "systemd 用户会话") {
		t.Fatal(err)
	}
	if _, err := os.Stat(m.path); !os.IsNotExist(err) {
		t.Fatal(err)
	}
}

func TestSystemdLogDefinition(t *testing.T) {
	root := t.TempDir()
	home := filepath.Join(root, "state %h $USER & test")
	if err := EnsureHome(home); err != nil {
		t.Fatal(err)
	}
	var commands []string
	m := serviceManager{platform: "linux", home: home, path: filepath.Join(root, unitName),
		run: func(_ context.Context, cmd string, args ...string) error {
			commands = append(commands, cmd+" "+strings.Join(args, " "))
			return nil
		}}
	cfg := config.Config{Home: home, ConfigPath: filepath.Join(home, "config.yaml")}
	logPath := filepath.Join(home, LogFile)
	if err := os.WriteFile(logPath, []byte("old\n"), 0644); err != nil {
		t.Fatal(err)
	}
	const binary = "/path with %h/sprout"
	if err := m.configure(t.Context(), true, cfg, binary); err != nil {
		t.Fatal(err)
	}
	got, err := m.ownedDefinition()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(root, "state %%h $USER & test", LogFile)
	logSettings := "UMask=0077\nStandardOutput=append:" + path + "\nStandardError=append:" + path + "\n"
	if strings.Count(string(got), logSettings) != 1 || !strings.Contains(string(got), `ExecStart=:"/path with %%h/sprout"`) {
		t.Fatalf("bad systemd paths: %s", got)
	}
	if strings.Count(strings.Join(commands, "\n"), "systemctl --user daemon-reload") != 1 {
		t.Fatal(commands)
	}
	info, err := os.Stat(logPath)
	if err != nil || info.Mode().Perm() != 0600 || info.Size() != 4 {
		t.Fatal(info, err)
	}
	if m.configure(t.Context(), true, cfg, "/another/sprout") == nil {
		t.Fatal("replaced a different registered binary")
	}
}

func TestSystemdLogRejectsLinks(t *testing.T) {
	home := t.TempDir()
	target := filepath.Join(home, "target")
	if err := os.WriteFile(target, []byte("protected"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, link := range []func(string, string) error{os.Link, os.Symlink} {
		logPath := filepath.Join(home, LogFile)
		if err := link(target, logPath); err != nil {
			t.Fatal(err)
		}
		if f, err := OpenLog(home); err == nil {
			f.Close()
			t.Fatal("log link accepted")
		}
		if err := os.Remove(logPath); err != nil {
			t.Fatal(err)
		}
	}
}
