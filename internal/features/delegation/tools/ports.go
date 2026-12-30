package tools

import (
	"context"

	webcap "github.com/dearsprout/sprout/internal/capabilities/web"
	delegationdata "github.com/dearsprout/sprout/internal/features/delegation/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
)

type Tools struct {
	*assistantdata.Registration
	Conversation  delegationdata.ConversationStore
	PublicReader  func(context.Context, string) (publicwebcontract.Page, error)
	Search        webcap.Searcher
	Store         any
	SubagentModel func(context.Context, string) (string, error)
}
