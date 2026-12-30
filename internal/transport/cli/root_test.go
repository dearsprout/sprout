package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"

	daemon "github.com/dearsprout/sprout/internal/bootstrap"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

func TestCommandContracts(t *testing.T) {
	home := filepath.Join(t.TempDir(), "instance")
	t.Setenv("SPROUT_HOME", home)
	t.Setenv("SPROUT_CONFIG", "")
	for _, tc := range []struct {
		args []string
		code int
	}{{[]string{"--home", home, "status", "--json"}, 0}, {[]string{"status", "--check", "--home", home}, 3}, {[]string{"version", "--json"}, 0}, {[]string{"bogus"}, 2}, {[]string{"logs", "-n", "-1"}, 2}, {[]string{"paths", "--home", "relative"}, 2}, {[]string{"version", "--timeout", "-1s"}, 2}, {[]string{"status", "--wat"}, 2}} {
		var out, errout bytes.Buffer
		err := Run(t.Context(), daemon.Commands(), tc.args, &out, &errout)
		if ExitCode(err) != tc.code {
			t.Errorf("%v: got %d (%v), want %d", tc.args, ExitCode(err), err, tc.code)
		}
	}
	if _, err := os.Stat(home); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("read-only status created home")
	}
	if ExitCode(context.Canceled) != 130 || ExitCode(errors.New("io")) != 1 || ExitCode(exit(4, errors.New("policy"))) != 4 {
		t.Fatal("exit mapping")
	}
}
func TestFreshCommandsAndLocalHome(t *testing.T) {
	home := t.TempDir()
	_ = os.Chmod(home, 0700)
	t.Setenv("SPROUT_HOME", home)
	other := t.TempDir()
	_ = os.Chmod(other, 0700)
	var out bytes.Buffer
	if err := Run(t.Context(), daemon.Commands(), []string{"paths", "--home", other}, &out, &out); err != nil {
		t.Fatal(err)
	}
	var paths map[string]string
	if err := json.Unmarshal(out.Bytes(), &paths); err != nil {
		t.Fatal(err)
	}
	if paths["state"] != other || paths["database"] != filepath.Join(other, "sprout.db") {
		t.Fatal(paths)
	}
	if os.Getenv("SPROUT_HOME") != home {
		t.Fatal("changed environment")
	}
	out.Reset()
	if err := Run(t.Context(), daemon.Commands(), []string{"paths"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), home) {
		t.Fatal("shared flags across command instances")
	}
}
func TestLogsRejectSpecialFilesAndSanitize(t *testing.T) {
	for _, kind := range []string{"symlink", "fifo", "regular"} {
		t.Run(kind, func(t *testing.T) {
			home := t.TempDir()
			_ = os.Chmod(home, 0700)
			p := filepath.Join(home, "daemon.log")
			switch kind {
			case "symlink":
				if err := os.Symlink("/etc/hosts", p); err != nil {
					t.Fatal(err)
				}
			case "fifo":
				if err := syscall.Mkfifo(p, 0600); err != nil {
					t.Fatal(err)
				}
			case "regular":
				if err := os.WriteFile(p, []byte("first\nsecond\n\x1b[31mlast\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			var out bytes.Buffer
			err := Run(t.Context(), daemon.Commands(), []string{"--home", home, "logs", "-n", "2"}, &out, &out)
			if kind != "regular" {
				if err == nil {
					t.Fatal("accepted special file")
				}
				return
			}
			if err != nil || out.String() != "second\n[31mlast\n" {
				t.Fatal(out.String(), err)
			}
		})
	}
}

func TestFileFlagsAndExplicitFalse(t *testing.T) {
	home, err := os.MkdirTemp("/tmp", "sprcfg-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(home) })
	if err := os.Chmod(home, 0700); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(home, "config.yaml")
	if err := os.WriteFile(path, []byte(`version: 1
cli:
  json: true
commands:
  status:
    check: true
`), 0600); err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Run(t.Context(), daemon.Commands(), []string{"--home", home, "status"}, &out, &out); ExitCode(err) != 3 {
		t.Fatal(err, out.String())
	}
	out.Reset()
	if err := Run(t.Context(), daemon.Commands(), []string{"--home", home, "status", "--check=false"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := Run(t.Context(), daemon.Commands(), []string{"--home", home, "--set", "SPROUT_DATABASE_PATH=" + filepath.Join(home, "custom.db"), "paths"}, &out, &out); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "custom.db") {
		t.Fatal(out.String())
	}
}

func TestDaemonWorkingDirectorySurvivesBuildCleanup(t *testing.T) {
	home := t.TempDir()
	script := filepath.Join(home, "daemon")
	if err := os.WriteFile(script, []byte("#!/bin/sh\ntest \"$PWD\" -ef \"$2\" && test . -ef \"$2\"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	build := t.TempDir()
	t.Chdir(build)
	cmd := control.DaemonCommand(script, control.Instance{Home: home})
	if err := os.Remove(build); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Run(); err != nil {
		t.Fatal(err)
	}
}

func TestReadOnlyCommandsLeaveEmptyHome(t *testing.T) {
	// macOS limits Unix socket paths to 104 bytes.
	home, err := os.MkdirTemp("/tmp", "sprhome-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(home) })
	t.Setenv("HOME", t.TempDir())
	t.Setenv("SPROUT_HOME", home)
	t.Setenv("SPROUT_WORKSPACE_DIR", filepath.Join(home, "workspace"))
	t.Setenv("SPROUT_CONFIG", "")
	for _, command := range []string{"help", "config", "status", "paths", "https", "doctor"} {
		args := []string{command}
		if command == "https" {
			args = append(args, "status")
		}
		var output bytes.Buffer
		err := Run(t.Context(), daemon.Commands(), args, &output, &output)
		if err != nil && command != "doctor" {
			t.Fatal(command, err)
		}
		if entries, e := os.ReadDir(home); e != nil || len(entries) > 0 {
			t.Fatal(command, "created files", entries, e)
		}
	}
}
