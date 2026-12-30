package cli

import "github.com/dearsprout/sprout/internal/transport/cli/control"

import (
	"context"
	"fmt"
	"time"
)

func (o *options) start(ctx context.Context, cfg control.Instance) (control.Status, error) {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	unlock, err := o.host.LockStartup(ctx, cfg.Home)
	if err != nil {
		return control.Status{}, fmt.Errorf("lock startup: %w", err)
	}
	defer unlock()
	return o.startLocked(ctx, cfg)
}

func (o *options) startLocked(ctx context.Context, cfg control.Instance) (control.Status, error) {
	return control.StartLocked(ctx, o.host, cfg)
}
