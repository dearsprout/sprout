package publicweb

import (
	"context"
	"github.com/dearsprout/sprout/internal/shared/network"
	web "github.com/dearsprout/sprout/internal/shared/publicweb"
)

func NewReader(config network.Route, screen func(context.Context, string, map[string]string) error) (func(context.Context, string) (web.Page, error), error) {
	n, err := configuredNetwork(config)
	if err != nil {
		return nil, err
	}
	n.screen = screen
	return func(ctx context.Context, address string) (web.Page, error) { return read(ctx, address, n) }, nil
}
func configuredNetwork(config network.Route) (networkState, error) {
	route := config
	if route == nil {
		return networkState{}, network.ErrBlocked
	}
	n := defaultNetwork()
	n.route = route
	return n, nil
}
