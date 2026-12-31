package cli

import (
	"encoding/json"
	"fmt"
	"net"
	"time"

	"github.com/dearsprout/sprout/internal/shared/network"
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
	var port string
	ifaces := command("interfaces", "List bindable local network interfaces (IPv4 first)", cobra.NoArgs, func(c *cobra.Command, _ []string) error {
		list := network.LocalInterfaces()
		if o.json {
			return json.NewEncoder(c.OutOrStdout()).Encode(list)
		}
		out := c.OutOrStdout()
		if _, err := fmt.Fprintf(out, "127.0.0.1:%s\t仅本机 (loopback)\n0.0.0.0:%s\t全部 IPv4 网口 (推荐)\n", port, port); err != nil {
			return err
		}
		for _, item := range list {
			addr := net.JoinHostPort(item.IP, port)
			tag := item.Family
			if item.DefaultRoute {
				tag += ", 默认路由"
			} else if item.Virtual {
				tag += ", 虚拟网卡"
			}
			if _, err := fmt.Fprintf(out, "%s\t%s (%s)\n", addr, item.Interface, tag); err != nil {
				return err
			}
		}
		return nil
	})
	ifaces.Flags().StringVar(&port, "port", "8780", "Port to display alongside each interface IP")
	root.AddCommand(ifaces)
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
		if !o.json && !opts.Check && opts.Operation == "" {
			opts.Progress = func(line string) { fmt.Fprintln(c.ErrOrStderr(), line) }
		}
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
