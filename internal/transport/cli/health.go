package cli

import (
	"encoding/json"
	"fmt"
	"github.com/spf13/cobra"
	"os"
	"time"
)

func addHealth(root *cobra.Command, o *options) {
	root.AddCommand(command("version", "Show build metadata", cobra.NoArgs, func(c *cobra.Command, _ []string) error {
		info := o.host.BuildInfo()
		if o.json {
			return json.NewEncoder(c.OutOrStdout()).Encode(info)
		}
		_, err := fmt.Fprintf(c.OutOrStdout(), "Sprout %s\ncommit: %s\nbuilt: %s\nschema: %d\ngo: %s\nprompts: %s\n", info.Version, info.Commit, info.BuiltAt, info.Schema, info.GoVersion, info.PromptRevision)
		return err
	}))
	var probe bool
	root.AddCommand(command("config", "Validate configuration without starting Sprout", cobra.NoArgs, func(c *cobra.Command, _ []string) error {
		if _, err := o.config(); err != nil {
			return err
		}
		if o.json {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]bool{"valid": true})
		}
		_, err := fmt.Fprintln(c.OutOrStdout(), "Configuration valid")
		return err
	}))
	doctor := command("doctor", "Check local configuration and database (read only)", cobra.NoArgs, func(c *cobra.Command, _ []string) error {
		cfg, err := o.config()
		if err != nil {
			return err
		}
		ctx, cancel := commandContext(c, o, 10*time.Second)
		defer cancel()
		checks, checkErr := cfg.Diagnose(ctx, probe)
		if o.json {
			err = json.NewEncoder(c.OutOrStdout()).Encode(map[string]any{"ok": checkErr == nil, "checks": checks})
		} else {
			for _, d := range checks {
				if _, err = fmt.Fprintf(c.OutOrStdout(), "%s: %t %s\n", d.Name, d.OK, terminalText(d.Detail)); err != nil {
					break
				}
			}
		}
		if err != nil {
			return err
		}
		return checkErr
	})
	doctor.Flags().BoolVar(&probe, "probe-model", false, "Send a minimal model request")
	root.AddCommand(doctor, command("migrate", "Initialize or validate the current SQLite schema", cobra.NoArgs, func(c *cobra.Command, _ []string) error {
		cfg, err := o.config()
		if err != nil {
			return err
		}
		if os.Getenv("SPROUT_MIGRATION_ID") != "" {
			o.timeout = 0
		}
		ctx, cancel := commandContext(c, o, 0)
		defer cancel()
		if err = cfg.Migrate(ctx); err != nil {
			return err
		}
		if o.json {
			return json.NewEncoder(c.OutOrStdout()).Encode(map[string]int{"schema": o.host.BuildInfo().Schema})
		}
		_, err = fmt.Fprintln(c.OutOrStdout(), "SQLite schema is up to date")
		return err
	}))
}
