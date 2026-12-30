package notifications

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	"strings"
	"time"
)

// An installation tag is a routing hint, separate from installation authentication.
func InstallationTag(id string) string {
	digest := sha256.Sum256([]byte("sprout.notification.installation.v1:" + strings.ToLower(id)))
	return hex.EncodeToString(digest[:16])
}

type Provider interface {
	Send(context.Context, notificationsdata.Request) notificationsdata.Outcome
}

type Store interface {
	ClaimNotification(context.Context, time.Time) (notificationsdata.Delivery, bool, error)
	PrepareNotification(context.Context, notificationsdata.Delivery, time.Time) (notificationsdata.Prepared, bool, error)
	CompleteNotification(context.Context, notificationsdata.Delivery, int64, notificationsdata.Outcome, time.Time) error
}

type Dispatcher struct {
	Store         Store
	Provider      Provider
	AssistantName func() string
}

func (d Dispatcher) DispatchOne(ctx context.Context, now time.Time) (bool, error) {
	if d.Provider == nil {
		return false, nil
	}
	row, found, err := d.Store.ClaimNotification(ctx, now)
	if err != nil || !found {
		return false, err
	}
	prepared, ready, err := d.Store.PrepareNotification(ctx, row, now)
	if err != nil {
		return true, err
	}
	if !ready {
		return true, d.Store.CompleteNotification(ctx, row, 0, notificationsdata.Outcome{Kind: notificationsdata.Suppressed}, now)
	}
	request := notificationsdata.Request{
		TargetKind: row.TargetKind, ID: row.ID, Token: prepared.Token, ExpiresAt: row.ExpiresAt,
		Alert: buildAlert(row, prepared.Content, d.AssistantName),
	}
	if row.InstallationID != "" {
		request.InstallationTag = InstallationTag(row.InstallationID)
	}
	sendCtx, cancel := context.WithTimeout(ctx, 8*time.Second)
	started := time.Now()
	outcome := d.Provider.Send(sendCtx, request)
	cancel()
	finishedAt := now.Add(time.Since(started))
	if ctx.Err() != nil {
		if outcome.Kind != notificationsdata.Accepted {
			return true, ctx.Err()
		}
		var complete context.CancelFunc
		ctx, complete = context.WithTimeout(context.WithoutCancel(ctx), 2*time.Second)
		defer complete()
	}
	if outcome.Kind == notificationsdata.Retry {
		minimum := finishedAt.Add(time.Duration(1<<max(0, min(row.Attempt-1, 6))) * time.Second)
		if outcome.RetryAt.Before(minimum) {
			outcome.RetryAt = minimum
		}
	}
	return true, d.Store.CompleteNotification(ctx, row, prepared.Revision, outcome, finishedAt)
}
