package https

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/config"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	localnet "github.com/dearsprout/sprout/internal/shared/network"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

// These operations are registered only on the private Unix socket.
func (h *Server) Command(ctx context.Context, op string) control.HTTPSResult {
	var info setup.HTTPSStatus
	var err error
	switch op {
	case "status":
		info = h.state.Load().info
	case "enable", "disable":
		info, err = h.SetHTTPS(ctx, op == "enable")
	case "reset":
		info, err = h.resetCA()
	default:
		err = errors.New("未知 HTTPS 操作")
	}
	if err != nil {
		return control.HTTPSResult{Error: err.Error()}
	}
	return control.HTTPSResult{HTTPSStatus: info.Absolute(localnet.AdvertiseAddress(h.address)), Running: true}
}

func Command(ctx context.Context, cfg config.Config, op string, saveOffline func(bool) error) (control.HTTPSResult, error) {
	var result control.HTTPSResult
	method := http.MethodPost
	if op == "status" {
		method = http.MethodGet
	} else {
		unlock, err := service.LockStartup(ctx, cfg.Home)
		if err != nil {
			return result, err
		}
		defer unlock()
	}
	// Never retry an ambiguous mutation. Fall back to disk only if no
	// connection was made and the daemon lock is free.
	for {
		err := service.Request(ctx, cfg.Home, method, "/https/"+op, &result)
		if !errors.Is(err, control.ErrStopped) {
			if err == nil && result.Error != "" {
				err = errors.New(result.Error)
			}
			return result, err
		}
		if op == "status" {
			break
		}
		unlock, err := service.Lock(cfg.Home, service.DaemonLock)
		if err == nil {
			defer unlock()
			break
		}
		if !errors.Is(err, service.ErrBusy) {
			return result, err
		}
		select {
		case <-ctx.Done():
			return result, ctx.Err()
		case <-time.After(75 * time.Millisecond):
		}
	}
	if op == "enable" || op == "disable" {
		enabled := op == "enable"
		if enabled {
			if _, err := openLocalCA(cfg.Home, false, false, caTargetIPs(cfg.Listen)...); err != nil {
				return result, fmt.Errorf("%w。请检查文件或用 sprout https reset 重建并重新信任", err)
			}
		}
		if err := saveOffline(enabled); err != nil {
			return result, err
		}
		result.Enabled = enabled
		return result, nil
	}
	ca, err := openLocalCA(cfg.Home, false, op == "reset", caTargetIPs(cfg.Listen)...)
	if err != nil {
		return result, err
	}
	result.HTTPSStatus = caInfo(ca, cfg.Listen, cfg.HTTPS).Absolute(localnet.AdvertiseAddress(cfg.Listen))
	if strings.HasSuffix(cfg.Listen, ":0") {
		result.URL, result.CertificateURL = "", ""
	}
	return result, nil
}
