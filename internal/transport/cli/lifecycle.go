package cli

import "github.com/dearsprout/sprout/internal/transport/cli/control"

import (
	"bufio"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"
)

func addLifecycle(root *cobra.Command, o *options) {
	for _, name := range []string{"run", "start", "stop", "restart", "status", "paths", "ui"} {
		name := name
		var noOpen, check, https bool
		c := command(name, "Manage local instance: "+name, cobra.NoArgs, func(c *cobra.Command, _ []string) error {
			if c.Flags().Changed("https") {
				o.overrides["SPROUT_HTTPS"] = strconv.FormatBool(https)
			}
			cfg, err := o.config()
			if err != nil {
				return err
			}
			timeout := time.Duration(0)
			if name != "run" {
				timeout = 55 * time.Second
			}
			ctx, cancel := commandContext(c, o, timeout)
			defer cancel()
			out := c.OutOrStdout()
			switch name {
			case "run":
				return cfg.Run(ctx, slog.New(slog.NewTextHandler(c.ErrOrStderr(), nil)))
			case "paths":
				return json.NewEncoder(out).Encode(map[string]string{"cacheRoot": cfg.CacheRoot, "cache": cfg.CacheDir, "assistantHome": cfg.AssistantHome, "workspace": cfg.WorkspaceDir, "state": cfg.Home, "database": cfg.DatabasePath, "promptsOverrides": filepath.Join(cfg.Home, "overrides", "prompts")})
			case "status":
				status, err := o.host.Probe(ctx, cfg.Home)
				if errors.Is(err, control.ErrStopped) {
					if o.json {
						err = json.NewEncoder(out).Encode(map[string]any{"ready": false, "state": "stopped"})
					} else {
						_, err = fmt.Fprintln(out, "Sprout is stopped")
					}
					if err != nil {
						return err
					}
					if check {
						return control.ErrStopped
					}
					return nil
				}
				if err != nil {
					return err
				}
				if o.json {
					return json.NewEncoder(out).Encode(status)
				}
				if _, err = fmt.Fprintf(out, "Sprout is running (PID %d)\n", status.PID); err != nil {
					return err
				}
				return printAddresses(out, status)
			case "stop":
				if err = o.host.Stop(ctx, cfg.Home); err != nil {
					return err
				}
				if o.json {
					return json.NewEncoder(out).Encode(map[string]string{"state": "stopped"})
				}
				_, err = fmt.Fprintln(out, "Sprout is stopped")
				return err
			}
			var status control.Status
			if name == "restart" {
				// Hold the same lock as start for the complete stop/start transition.
				unlock, e := o.host.LockStartup(ctx, cfg.Home)
				if e != nil {
					return e
				}
				defer unlock()
				if e = o.host.StopLocked(ctx, cfg.Home); e != nil {
					return e
				}
				status, err = o.startLocked(ctx, cfg)
			} else if name == "ui" && o.noStart {
				status, err = o.host.Probe(ctx, cfg.Home)
			} else {
				status, err = o.start(ctx, cfg)
			}
			if err != nil {
				return err
			}
			if o.json {
				err = json.NewEncoder(out).Encode(status)
			} else {
				err = printAddresses(out, status)
			}
			if err == nil && name == "ui" && !noOpen {
				return openBrowser(ctx, status.URL)
			}
			return err
		})
		if name == "run" || name == "start" {
			c.Flags().BoolVar(&https, "https", false, "Enable built-in HTTPS for this start only")
		}
		if name == "ui" {
			c.Flags().BoolVar(&noOpen, "no-open", false, "Print URL without opening a browser")
		}
		if name == "status" {
			c.Flags().BoolVar(&check, "check", false, "Exit 3 when stopped")
		}
		root.AddCommand(c)
	}
	var lines int
	var follow bool
	logs := command("logs", "Read instance log", cobra.NoArgs, func(c *cobra.Command, _ []string) error {
		if lines < 0 || lines > 100000 {
			return exit(2, errors.New("lines must be between 0 and 100000"))
		}
		cfg, err := o.config()
		if err != nil {
			return err
		}
		ctx, cancel := commandContext(c, o, 0)
		defer cancel()
		f, err := os.OpenFile(filepath.Join(cfg.Home, o.host.LogFile), os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil {
			return err
		}
		if !st.Mode().IsRegular() {
			return exit(4, errors.New("log must be a regular file"))
		}
		// Keep only the requested tail; do not retain the complete log in memory.
		scanner := bufio.NewScanner(f)
		scanner.Buffer(make([]byte, 4096), 1<<20)
		tail := make([]string, 0, lines)
		index := 0
		emit := func(s string) error {
			s = terminalText(s)
			if o.json {
				return json.NewEncoder(c.OutOrStdout()).Encode(map[string]string{"line": s})
			}
			_, e := fmt.Fprintln(c.OutOrStdout(), s)
			return e
		}
		for scanner.Scan() {
			if lines > 0 {
				if len(tail) < lines {
					tail = append(tail, scanner.Text())
				} else {
					tail[index] = scanner.Text()
					index = (index + 1) % lines
				}
			}
		}
		if err = scanner.Err(); err != nil {
			return err
		}
		for i := 0; i < len(tail); i++ {
			if err = emit(tail[(index+i)%len(tail)]); err != nil {
				return err
			}
		}
		if !follow {
			return nil
		}
		reader := bufio.NewReader(f)
		pending := ""
		ticker := time.NewTicker(200 * time.Millisecond)
		defer ticker.Stop()
		for {
			part, e := reader.ReadString('\n')
			pending += part
			if strings.HasSuffix(pending, "\n") {
				if err = emit(strings.TrimSuffix(pending, "\n")); err != nil {
					return err
				}
				pending = ""
			}
			if len(pending) > 1<<20 {
				return errors.New("log line too large")
			}
			if e != nil && !errors.Is(e, io.EOF) {
				return e
			}
			if errors.Is(e, io.EOF) {
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-ticker.C:
				}
				st, e := f.Stat()
				if e != nil {
					return e
				}
				offset, e := f.Seek(0, io.SeekCurrent)
				if e != nil {
					return e
				}
				if st.Size() < offset {
					if _, e = f.Seek(0, io.SeekStart); e != nil {
						return e
					}
					reader.Reset(f)
					pending = ""
				}
			}
		}
	})
	logs.Flags().IntVarP(&lines, "lines", "n", 100, "Number of tail lines")
	logs.Flags().BoolVarP(&follow, "follow", "f", false, "Follow appended log lines")
	root.AddCommand(logs)
}
