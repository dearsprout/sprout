// Command sprout starts and manages the local assistant service.
package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	daemon "github.com/dearsprout/sprout/internal/bootstrap"
	"github.com/dearsprout/sprout/internal/bootstrap/supervisor"
	"github.com/dearsprout/sprout/internal/transport/cli"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == supervisor.Command {
		os.Exit(supervisor.Run(os.Args[2:]))
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := cli.Run(ctx, daemon.Commands(), os.Args[1:], os.Stdout, os.Stderr)
	stop()
	if err != nil {
		fmt.Fprintf(os.Stderr, "sprout: %v\n", err)
		os.Exit(cli.ExitCode(err))
	}
}
