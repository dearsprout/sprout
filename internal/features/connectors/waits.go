package connectors

import (
	"context"
	"errors"
	"strings"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
)

type WaitStore interface {
	WaitingConnectors(context.Context) ([]string, error)
	ResumeConnectorChats(context.Context, string) error
}
type Directory interface {
	Get(context.Context, string) (cc.Entry, error)
}

// ResumeCards checks only outstanding cards. A periodic check also covers a
// connection made before the answer was published, or just before a restart.
func ResumeCards(ctx context.Context, s WaitStore, d Directory, ready func(context.Context, string) bool) error {
	ids, err := s.WaitingConnectors(ctx)
	if err != nil {
		return err
	}
	for _, id := range ids {
		if role, ok := strings.CutPrefix(id, chatdata.ModelWaitPrefix); ok {
			if ready != nil && ready(ctx, role) {
				if err := s.ResumeConnectorChats(ctx, id); err != nil {
					return err
				}
			}
			continue
		}
		entry, err := d.Get(ctx, id)
		if errors.Is(err, cc.ErrNoIPhone) {
			continue
		}
		if err != nil {
			return err
		}
		if entry.Available && entry.State == cc.Connected && !entry.NeedsReauth {
			if err := s.ResumeConnectorChats(ctx, id); err != nil {
				return err
			}
		}
	}
	return nil
}
