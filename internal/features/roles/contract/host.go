package contract

import (
	"context"

	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

type Namespace struct {
	Description string   `json:"description,omitempty"`
	Name        string   `json:"name"`
	Tools       []string `json:"tools"`
}

// Host extends the generic tool port with work-scoped product operations.
type Host interface {
	tool.Host[workdata.Work, permissions.Action, agent.Item]
	LookupEntry(name string) (Entry, bool)
	ResearchInventory(ctx context.Context) []proactivitydata.ResearchTool
	FilterPrompt(ctx context.Context, work workdata.Work, text string) (string, error)

	Namespaces(ctx context.Context, work workdata.Work) []Namespace
	NamespaceGuidance(ctx context.Context, work workdata.Work) string
	RecoverInterruptedDelegation(ctx context.Context, work workdata.Work, call tool.Call) (string, bool, error)
	ResolveModelImages(ctx context.Context, work workdata.Work, history []agent.Item) ([]agent.Item, error)
	RecoverInterruptedEffect(ctx context.Context, work workdata.Work, call tool.Call) (string, bool, error)
}
