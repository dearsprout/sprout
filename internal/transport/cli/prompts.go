package cli

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/spf13/cobra"
)

func runPrompts(home string, args []string, out io.Writer) error {
	dir := filepath.Join(home, "overrides", "prompts")
	if len(args) == 2 && args[0] == "export" {
		if err := prompt.Export(dir, args[1]); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, filepath.Join(dir, filepath.FromSlash(args[1])+".md"))
		return err
	}
	if len(args) != 1 {
		return errors.New("usage: sprout prompts list|export ID|validate|apply")
	}
	var snapshot prompt.Snapshot
	var err error
	switch args[0] {
	case "list":
		var catalog *prompt.Catalog
		catalog, err = prompt.Open(dir)
		if err == nil {
			snapshot, err = catalog.Reload()
		}
	case "validate":
		snapshot, err = prompt.Validate(dir)
	case "apply":
		snapshot, err = prompt.Apply(dir)
	default:
		return errors.New("usage: sprout prompts list|export ID|validate|apply")
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(struct {
		Directory string        `json:"directory"`
		Revision  string        `json:"revision"`
		Prompts   []prompt.Info `json:"prompts"`
	}{dir, snapshot.Revision(), snapshot.List()})
}

func addPrompts(root *cobra.Command, o *options) {
	parent := &cobra.Command{Use: "prompts", Short: "Manage instance prompt overrides"}
	parent.RunE = func(c *cobra.Command, _ []string) error { return c.Help() }
	for _, name := range []string{"list", "export", "validate", "apply"} {
		name := name
		count := cobra.NoArgs
		if name == "export" {
			count = cobra.ExactArgs(1)
		}
		parent.AddCommand(command(name, "Prompt "+name, count, func(c *cobra.Command, args []string) error {
			cfg, err := o.config()
			if err != nil {
				return err
			}
			return exit(4, runPrompts(cfg.Home, append([]string{name}, args...), c.OutOrStdout()))
		}))
	}
	var builtin bool
	show := command("show ID", "Show effective prompt", cobra.ExactArgs(1), func(c *cobra.Command, args []string) error {
		cfg, err := o.config()
		if err != nil {
			return err
		}
		s := prompt.Defaults()
		if !builtin {
			catalog, e := prompt.Open(filepath.Join(cfg.Home, "overrides", "prompts"))
			if e != nil {
				return exit(4, e)
			}
			s, err = catalog.Reload()
			if err != nil {
				return exit(4, err)
			}
		}
		for _, i := range s.List() {
			if i.ID == args[0] {
				body := promptdata.Resolve(prompt.WithSnapshot(c.Context(), s), i.ID)
				if o.json {
					var base string
					for _, d := range prompt.Defaults().List() {
						if d.ID == i.ID {
							base = d.SHA256
						}
					}
					return json.NewEncoder(c.OutOrStdout()).Encode(map[string]string{"id": i.ID, "source": i.Source, "sha256": i.SHA256, "baseSha256": base, "body": body})
				}
				_, err = fmt.Fprint(c.OutOrStdout(), terminalText(body))
				return err
			}
		}
		return exit(4, fmt.Errorf("unknown prompt id: %s", args[0]))
	})
	show.Flags().BoolVar(&builtin, "default", false, "Show embedded default")
	var all bool
	reset := command("reset [ID]", "Remove overrides, retaining draft files", cobra.MaximumNArgs(1), func(c *cobra.Command, args []string) error {
		if (all && len(args) != 0) || (!all && len(args) != 1) {
			return exit(2, errors.New("use reset ID or reset --all"))
		}
		cfg, err := o.config()
		if err != nil {
			return err
		}
		id := ""
		if len(args) > 0 {
			id = args[0]
		}
		s, err := prompt.Reset(filepath.Join(cfg.Home, "overrides", "prompts"), id, all)
		if err != nil {
			return exit(4, err)
		}
		return json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"revision": s.Revision(), "prompts": s.List()})
	})
	reset.Flags().BoolVar(&all, "all", false, "Reset all overrides")
	diff := command("diff [ID]", "Compare draft (or active bundle) with defaults", cobra.MaximumNArgs(1), func(c *cobra.Command, args []string) error {
		cfg, err := o.config()
		if err != nil {
			return err
		}
		dir := filepath.Join(cfg.Home, "overrides", "prompts")
		s, err := prompt.Validate(dir)
		if errors.Is(err, os.ErrNotExist) {
			catalog, e := prompt.Open(dir)
			if e != nil {
				return exit(4, e)
			}
			s, err = catalog.Reload()
		}
		if err != nil {
			return exit(4, err)
		}
		diffs := []map[string]string{}
		found := len(args) == 0
		base := prompt.Defaults()
		for _, i := range s.List() {
			if len(args) > 0 && i.ID != args[0] {
				continue
			}
			found = true
			a := promptdata.Resolve(prompt.WithSnapshot(c.Context(), base), i.ID)
			b := promptdata.Resolve(prompt.WithSnapshot(c.Context(), s), i.ID)
			if a == b {
				continue
			}
			text := unifiedPrompt(i.ID, a, b)
			diffs = append(diffs, map[string]string{"id": i.ID, "diff": text})
			if !o.json {
				if _, err = fmt.Fprint(c.OutOrStdout(), terminalText(text)); err != nil {
					return err
				}
			}
		}
		if !found {
			return exit(4, fmt.Errorf("unknown prompt id: %s", args[0]))
		}
		if o.json {
			return json.NewEncoder(c.OutOrStdout()).Encode(diffs)
		}
		return nil
	})
	parent.AddCommand(show, reset, diff)
	root.AddCommand(parent)
}

func unifiedPrompt(id, a, b string) string {
	lines := func(s string) []string {
		if s == "" {
			return nil
		}
		return strings.Split(strings.TrimSuffix(s, "\n"), "\n")
	}
	left, right := lines(a), lines(b)
	var out strings.Builder
	fmt.Fprintf(&out, "--- default/%s\n+++ override/%s\n@@ -1,%d +1,%d @@\n", id, id, len(left), len(right))
	for _, l := range left {
		fmt.Fprintf(&out, "-%s\n", l)
	}
	if !strings.HasSuffix(a, "\n") {
		out.WriteString("\\ No newline at end of file\n")
	}
	for _, l := range right {
		fmt.Fprintf(&out, "+%s\n", l)
	}
	if !strings.HasSuffix(b, "\n") {
		out.WriteString("\\ No newline at end of file\n")
	}
	return out.String()
}
