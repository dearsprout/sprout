package realtime

import (
	outbound "github.com/dearsprout/sprout/internal/adapters/network"
)

func fixtureNewRealtimeProvider(cfg RealtimeConfig) (*RealtimeProvider, error) {
	r, err := outbound.New(outbound.Config{})
	if err != nil {
		return nil, err
	}
	cfg.Network = r
	return NewRealtimeProvider(cfg)
}
