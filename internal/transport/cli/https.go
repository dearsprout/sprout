package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/dearsprout/sprout/internal/transport/cli/control"
	"github.com/spf13/cobra"
)

func printAddresses(out io.Writer, status control.Status) error {
	_, err := fmt.Fprintln(out, status.URL)
	if err == nil && status.HTTPSURL != "" {
		_, err = fmt.Fprintln(out, status.HTTPSURL)
	}
	return err
}

func addHTTPS(root *cobra.Command, o *options) {
	c := command("https <status|enable|disable|reset>", "管理本机 HTTPS 和 CA 证书", cobra.ExactArgs(1), func(c *cobra.Command, args []string) error {
		op := args[0]
		switch op {
		case "status", "enable", "disable", "reset":
		default:
			return exit(2, fmt.Errorf("unknown https command %q", op))
		}
		cfg, err := o.config()
		if err != nil {
			return err
		}
		ctx, cancel := commandContext(c, o, 55*time.Second)
		defer cancel()
		result, err := cfg.HTTPS(ctx, op)
		if err != nil {
			return err
		}
		if op == "reset" {
			fmt.Fprintln(c.ErrOrStderr(), "CA 已重建，请在各设备上移除旧证书，核对新指纹后重新信任。")
		}
		out := c.OutOrStdout()
		if o.json {
			return json.NewEncoder(out).Encode(result)
		}
		state := "已关闭"
		if result.Enabled {
			state = "已开启"
		}
		if !result.Running {
			state += "（实例未运行，按启动配置显示）"
		}
		if _, err = fmt.Fprintln(out, "HTTPS", state); err != nil {
			return err
		}
		for _, item := range [][2]string{{"访问地址", result.URL}, {"证书下载", result.CertificateURL}, {"CA SHA-256", result.Fingerprint}, {"CA 有效期至", result.ExpiresAt}} {
			if item[1] != "" {
				if _, err = fmt.Fprintln(out, item[0], item[1]); err != nil {
					return err
				}
			}
		}
		return nil
	})
	c.ValidArgs = []string{"status", "enable", "disable", "reset"}
	root.AddCommand(c)
}
