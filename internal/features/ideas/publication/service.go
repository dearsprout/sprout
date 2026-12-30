// Package publication verifies external evidence before a local commit.
package publication

import (
	"context"
	"sync"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
)

type Service struct {
	proactivitydata.PublicationStore
	rules     ideasdata.Operations
	mu        sync.RWMutex
	reader    func(context.Context, string) (publicwebcontract.Page, error)
	review    func(context.Context, proactivitydata.DeliveryPacket) (proactivitydata.DeliveryDecision, error)
	plans     []string
	authorize func(context.Context, connectorcontract.SyncAuthorization) (connectorcontract.SyncAuthorization, error)
}

func New(repo proactivitydata.PublicationStore, rules ideasdata.Operations) proactivitydata.PublicationService {
	return &Service{PublicationStore: repo, rules: rules}
}
