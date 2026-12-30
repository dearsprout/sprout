package cli

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/dearsprout/sprout/internal/transport/cli/control"
	"github.com/spf13/cobra"
)

func addMaintenance(root *cobra.Command, o *options) {
	init := command("init-listen ADDRESS", "Initialize the listening address on first install", cobra.ExactArgs(1), func(_ *cobra.Command, a []string) error {
		cfg, err := o.config()
		if err != nil {
			return err
		}
		return cfg.InitListen(a[0])
	})
	init.Hidden = true
	root.AddCommand(init)
	auto := &cobra.Command{Use: "autostart", Short: "Manage the user service"}
	for _, op := range []string{"enable", "disable", "status"} {
		auto.AddCommand(command(op, op+" autostart", cobra.NoArgs, func(c *cobra.Command, _ []string) error {
			cfg, err := o.config()
			if err != nil {
				return err
			}
			ctx, cancel := commandContext(c, o, 55*time.Second)
			defer cancel()
			result, err := cfg.Autostart(ctx, op, o.noStart)
			if err != nil {
				return err
			}
			if o.json {
				return json.NewEncoder(c.OutOrStdout()).Encode(result)
			}
			_, err = fmt.Fprintf(c.OutOrStdout(), "%s enabled=%t running=%t\n", result.Manager, result.Enabled, result.Running)
			return err
		}))
	}
	root.AddCommand(auto)
	var opts control.UpdateOptions
	update := command("update", "Check or install a release", cobra.NoArgs, func(c *cobra.Command, _ []string) error {
		cfg, err := o.config()
		if err != nil {
			return err
		}
		ctx, cancel := commandContext(c, o, 0)
		defer cancel()
		opts.NoStart = o.noStart
		status, err := cfg.Update(ctx, opts)
		if o.json {
			if e := json.NewEncoder(c.OutOrStdout()).Encode(status); e != nil {
				return e
			}
		} else if err == nil {
			_, err = fmt.Fprintf(c.OutOrStdout(), "Sprout %s  最新版本 %s  %s\n", status.CurrentVersion, status.LatestVersion, status.State)
		}
		return err
	})
	update.Flags().BoolVar(&opts.Check, "check", false, "Check without installing")
	update.Flags().StringVar(&opts.Version, "version", "", "Select an exact semantic version")
	update.Flags().StringVar(&opts.URL, "release-url", "", "Override the release base URL")
	update.Flags().StringVar(&opts.Operation, "operation", "", "Continue an approved update")
	_ = update.Flags().MarkHidden("operation")
	root.AddCommand(update)
}
