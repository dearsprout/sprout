package http

import (
	outbound "github.com/dearsprout/sprout/internal/adapters/network"
	"testing"
)

func fixtureRoute(t *testing.T) *outbound.Route {
	t.Helper()
	r, err := outbound.New(outbound.Config{})
	if err != nil {
		t.Fatal(err)
	}
	return r
}
