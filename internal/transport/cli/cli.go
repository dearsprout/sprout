// Package cli implements the local Sprout control plane.
package cli

import "github.com/dearsprout/sprout/internal/shared/network"

import "github.com/dearsprout/sprout/internal/transport/cli/control"

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/mattn/go-isatty"
	"github.com/spf13/cobra"
)

type exitError struct {
	code int
	err  error
}

func (e *exitError) Error() string { return e.err.Error() }
func (e *exitError) Unwrap() error { return e.err }
func exit(code int, err error) error {
	if err == nil {
		return nil
	}
	return &exitError{code, err}
}
func ExitCode(err error) int {
	if err == nil {
		return 0
	}
	if errors.Is(err, context.Canceled) {
		return 130
	}
	var e *exitError
	if errors.As(err, &e) {
		return e.code
	}
	if errors.Is(err, control.ErrStopped) {
		return 3
	}
	return 1
}

type options struct {
	host          control.Host
	settingArgs   []string
	configPath    string
	overrides     map[string]string
	home          string
	json, noStart bool
	timeout       time.Duration
}

func (o *options) config() (control.Instance, error) {
	if o.home != "" && !filepath.IsAbs(o.home) {
		return control.Instance{}, exit(2, errors.New("--home must be an absolute path"))
	}
	cfg, err := o.host.Load(o.home, o.configPath, o.overrides)
	if err != nil {
		return cfg, exit(2, err)
	}
	if info, e := os.Lstat(cfg.Home); e == nil && (!info.IsDir() || info.Mode().Perm()&0077 != 0) {
		return cfg, exit(2, errors.New("home must be a private directory (0700)"))
	}
	return cfg, nil
}
func (o *options) connected(ctx context.Context, cfg control.Instance) (*localClient, error) {
	status, err := o.host.Probe(ctx, cfg.Home)
	if errors.Is(err, control.ErrStopped) && !o.noStart {
		status, err = o.start(ctx, cfg)
	}
	if err != nil {
		return nil, err
	}
	return newLocalClient(status.URL)
}
func command(use, description string, count cobra.PositionalArgs, run func(*cobra.Command, []string) error) *cobra.Command {
	c := &cobra.Command{Use: use, Short: description, RunE: run}
	c.Args = func(c *cobra.Command, args []string) error { return exit(2, count(c, args)) }
	return c
}

// NewRootCmd returns a fresh command graph; no flags or instance state are shared.
func NewRootCmd(host control.Host) *cobra.Command {
	o := &options{host: host}
	root := &cobra.Command{Use: "sprout", Short: "Manage the local Sprout assistant", SilenceUsage: true, SilenceErrors: true}
	root.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
	root.Args = func(_ *cobra.Command, args []string) error {
		if len(args) > 0 {
			return exit(2, fmt.Errorf("unknown command %q", args[0]))
		}
		return nil
	}
	root.SetFlagErrorFunc(func(_ *cobra.Command, err error) error { return exit(2, err) })
	root.PersistentFlags().StringVar(&o.configPath, "config", "", "Configuration YAML file")
	root.PersistentFlags().StringArrayVar(&o.settingArgs, "set", nil, "Override server setting KEY=value (prefer files for secrets)")
	root.PersistentFlags().StringVar(&o.home, "home", "", "Instance state directory")
	root.PersistentFlags().BoolVar(&o.json, "json", false, "Print JSON (NDJSON for streams)")
	root.PersistentFlags().DurationVar(&o.timeout, "timeout", 0, "Command timeout, e.g. 30s")
	root.PersistentFlags().BoolVar(&o.noStart, "no-start", false, "Fail if the service is stopped")
	root.PersistentPreRunE = func(c *cobra.Command, _ []string) error {
		o.overrides = map[string]string{}
		for _, item := range o.settingArgs {
			key, value, ok := strings.Cut(item, "=")
			if !ok || key == "" {
				return exit(2, errors.New("--set requires KEY=value"))
			}
			o.overrides[key] = value
		}
		if o.home != "" && !filepath.IsAbs(o.home) {
			return exit(2, errors.New("--home must be an absolute path"))
		}
		var file control.Defaults
		if c.Name() != "version" {
			if o.host.Preflight != nil {
				if err := o.host.Preflight(c.Context(), o.home, c.Name()); err != nil {
					return err
				}
			}
			var err error
			file, err = o.host.Defaults(o.home, o.configPath)
			if err != nil {
				return exit(2, err)
			}
		}
		for name, value := range file.Commands[c.Name()] {
			flag := c.LocalNonPersistentFlags().Lookup(name)
			if flag == nil {
				return exit(2, fmt.Errorf("unknown %s command setting %s", c.Name(), name))
			}
			if !flag.Changed {
				if err := c.Flags().Set(name, value); err != nil {
					return exit(2, fmt.Errorf("invalid %s command setting %s", c.Name(), name))
				}
			}
		}
		for _, name := range []string{"json", "timeout", "no-start"} {
			if c.Flags().Changed(name) {
				continue
			}
			value, ok := os.LookupEnv("SPROUT_CLI_" + strings.ToUpper(strings.ReplaceAll(name, "-", "_")))
			if !ok {
				value, ok = file.CLI[name]
			}
			if ok {
				if err := c.Flags().Set(name, value); err != nil {
					return exit(2, fmt.Errorf("invalid %s configuration", name))
				}
			}
		}
		if c.Flags().Changed("timeout") && o.timeout <= 0 {
			return exit(2, errors.New("--timeout must be positive"))
		}
		return nil
	}
	token := command("access-token [rotate]", "Create or replace the external access token and display it once", cobra.MaximumNArgs(1), func(c *cobra.Command, args []string) error {
		if len(args) == 1 && args[0] != "rotate" {
			return exit(2, errors.New("expected access-token [rotate]"))
		}
		out, ok := c.OutOrStdout().(*os.File)
		if o.json || !ok || !isatty.IsTerminal(out.Fd()) {
			return exit(2, errors.New("access-token requires terminal output and --json=false"))
		}
		cfg, err := o.config()
		if err != nil {
			return err
		}
		secret, err := cfg.GenerateAccessToken(len(args) == 1)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(out, secret)
		return err
	})
	root.AddCommand(token)
	addLifecycle(root, o)
	addMaintenance(root, o)
	addHTTPS(root, o)
	addHealth(root, o)
	addPrompts(root, o)
	addChat(root, o)
	completion := command("completion [bash|zsh|fish]", "Generate shell completion", cobra.ExactArgs(1), func(c *cobra.Command, args []string) error {
		switch args[0] {
		case "bash":
			return root.GenBashCompletionV2(c.OutOrStdout(), true)
		case "zsh":
			return root.GenZshCompletion(c.OutOrStdout())
		case "fish":
			return root.GenFishCompletion(c.OutOrStdout(), true)
		}
		return exit(2, errors.New("expected bash, zsh or fish"))
	})
	root.CompletionOptions.DisableDefaultCmd = true
	root.AddCommand(completion)
	return root
}

func Run(ctx context.Context, host control.Host, args []string, out, stderr io.Writer) error {
	root := NewRootCmd(host)
	root.SetArgs(args)
	root.SetOut(out)
	root.SetErr(stderr)
	root.SetIn(os.Stdin)
	err := root.ExecuteContext(ctx)
	if err != nil {
		return fmt.Errorf("%s: %w", "command failed", err)
	}
	return nil
}

// commandContext keeps deadlines scoped to one invocation, including streaming.
func commandContext(c *cobra.Command, o *options, fallback time.Duration) (context.Context, context.CancelFunc) {
	d := fallback
	if o.timeout > 0 {
		d = o.timeout
	}
	if d == 0 {
		return context.WithCancel(c.Context())
	}
	return context.WithTimeout(c.Context(), d)
}

func validateLocalAddress(address string) error {
	u, err := url.Parse(address)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || u.Port() == "" {
		return errors.New("invalid local WebUI address")
	}
	ip := net.ParseIP(u.Hostname())
	if !network.ListenIP(ip) {
		return errors.New("invalid local WebUI address")
	}
	return nil
}

func openBrowser(ctx context.Context, address string) error {
	if err := validateLocalAddress(address); err != nil {
		return err
	}
	command := "xdg-open"
	if runtime.GOOS == "darwin" {
		command = "open"
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	if err := exec.CommandContext(ctx, command, address).Run(); err != nil {
		return fmt.Errorf("open browser: %w", err)
	}
	return nil
}
