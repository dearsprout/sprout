package contract

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type Delivery struct {
	EarlierMessages []string               `json:"earlierMessages,omitempty"`
	QuickReplies    *chatdata.QuickReplies `json:"quickReplies,omitempty"`
	SessionID       string                 `json:"sessionId"`
	Text            string                 `json:"text"`
	ExpiresAt       *time.Time             `json:"expiresAt,omitempty"`
}

func DecodeDelivery(payload []byte) (Delivery, error) {
	var item Delivery
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(payload, &fields); err != nil {
		return item, err
	}
	// Use the stored field names exactly. Struct decoding also matches keys that differ only in case.
	if json.Unmarshal(fields["sessionId"], &item.SessionID) != nil || json.Unmarshal(fields["text"], &item.Text) != nil ||
		strings.TrimSpace(item.SessionID) == "" || strings.TrimSpace(item.Text) == "" ||
		strings.ContainsRune(item.SessionID, 0) || strings.ContainsRune(item.Text, 0) {
		return item, errors.New("invalid delivery fields")
	}
	if raw, ok := fields["earlierMessages"]; ok {
		if err := json.Unmarshal(raw, &item.EarlierMessages); err != nil || len(item.EarlierMessages) > 3 {
			return item, errors.New("invalid delivery bubbles")
		}
		for _, m := range item.EarlierMessages {
			if strings.TrimSpace(m) == "" || strings.ContainsRune(m, 0) {
				return item, errors.New("invalid delivery bubble")
			}
		}
	}
	if raw, ok := fields["quickReplies"]; ok {
		var offer chatdata.QuickReplies
		if json.Unmarshal(raw, &offer) == nil && len(offer.Options) >= 2 && len(offer.Options) <= 4 {
			item.QuickReplies = &offer
		}
	}
	if expiry, ok := fields["expiresAt"]; ok {
		if err := json.Unmarshal(expiry, &item.ExpiresAt); err != nil {
			return item, err
		}
		if item.ExpiresAt != nil {
			_, offset := item.ExpiresAt.Zone()
			year := item.ExpiresAt.UTC().Year()
			const maxOffset = 15*3600 + 59*60
			if item.ExpiresAt.Year() < 1 || year < 1 || year > 9999 || offset < -maxOffset || offset > maxOffset {
				return item, errors.New("invalid delivery expiry")
			}
		}
	}
	return item, nil
}

type PendingDelivery struct {
	Key          string
	JobID        string
	Raw          []byte
	Created      int64
	TaskSession  string
	TaskWorkID   string
	ReminderDue  *time.Time
	TaskTimeZone string
}

const ReminderCatchupWindow = 24 * time.Hour

const reminderCatchupGrace = 5 * time.Minute

func Quiet(settings workdata.Settings, now time.Time) bool {
	if settings.QuietFrom == "" || settings.QuietTo == "" || settings.QuietFrom == settings.QuietTo {
		return false
	}
	zone, err := time.LoadLocation(settings.TimeZone)
	if err != nil {
		zone = time.UTC
	}
	current := now.In(zone).Format("15:04")
	if settings.QuietFrom < settings.QuietTo {
		return current >= settings.QuietFrom && current < settings.QuietTo
	}
	return current >= settings.QuietFrom || current < settings.QuietTo
}

const (
	RecheckInterval    = time.Minute
	RetryInterval      = 30 * time.Second
	OnboardingDeadline = 24 * time.Hour
)

func (pending PendingDelivery) Prepare(now time.Time) (Delivery, string) {
	item, err := DecodeDelivery(pending.Raw)
	var failure string
	switch {
	case err != nil:
		failure = "invalid delivery payload"
	case pending.JobID != "" && pending.TaskSession == "":
		failure = "delivery has no verified task run"
	case pending.TaskSession != "" && pending.TaskSession != item.SessionID:
		failure = "delivery session does not match the task"
	}
	if failure == "" && (item.ExpiresAt == nil || item.ExpiresAt.After(now)) {
		if pending.ReminderDue != nil && now.Sub(*pending.ReminderDue) >= reminderCatchupGrace {
			due := pending.ReminderDue.UTC()
			if zone, err := time.LoadLocation(pending.TaskTimeZone); err == nil {
				due = due.In(zone)
			}
			item.Text += "\n\n⏰ " + due.Format("2006-01-02 15:04 MST")
		}
	}
	return item, failure
}

func NextAttempt(now time.Time, expiry *time.Time) time.Time {
	next := now.Add(RecheckInterval)
	if expiry != nil && expiry.Before(next) {
		return *expiry
	}
	return next
}
