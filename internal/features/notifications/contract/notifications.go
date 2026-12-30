package contract

import (
	"encoding/json"
	"time"
)

type Authorization string

const (
	Unknown       Authorization = "unknown"
	NotDetermined Authorization = "notDetermined"
	Denied        Authorization = "denied"
	Authorized    Authorization = "authorized"
	Provisional   Authorization = "provisional"
	Ephemeral     Authorization = "ephemeral"
)

func (a Authorization) Valid() bool {
	switch a {
	case Unknown, NotDetermined, Denied, Authorized, Provisional, Ephemeral:
		return true
	default:
		return false
	}
}

type Settings struct {
	Enabled         bool          `json:"enabled"`
	Authorization   Authorization `json:"authorization"`
	TokenRegistered bool          `json:"tokenRegistered"`
}

type SettingsChange struct {
	Enabled       *bool
	Authorization *Authorization
	TokenPresent  bool
	Token         []byte
}

const MaxTokenBytes = 512

type Target struct {
	TargetKind string `json:"targetKind"`
	FeedRunID  string `json:"feedRunId,omitempty"`
	SessionID  string `json:"sessionId"`
	MessageID  string `json:"messageId"`
}

type Delivery struct {
	TargetKind     string
	NewCount       int
	ID             string
	InstallationID string
	SubscriptionID string
	Attempt        int
	ExpiresAt      time.Time
}

// Prepared is resolved on each attempt. The queue never stores preview text.
type Prepared struct {
	Token    []byte
	Revision int64
	Content  Content
}

type Content struct {
	Primary       bool
	SessionTitle  string
	Text          string
	MediaType     string
	ReferenceKind string
	Approval      bool
	Headline      string
}

type Alert struct {
	Title string `json:"title"`
	Body  string `json:"body"`
}

type Phone struct {
	InstallationID string
	Token          []byte
	Registered     time.Time
}

type PushKind int

const (
	AlertPush PushKind = iota
	VoIPPush
	AlarmPush
)

type Request struct {
	Push            PushKind
	TargetKind      string
	Alert           Alert
	ID              string
	InstallationTag string
	Token           []byte
	ExpiresAt       time.Time
}

// APNSPayload returns nil if an ordinary alert exceeds the encoded size limit.
func (r Request) APNSPayload() []byte {
	switch r.Push {
	case VoIPPush:
		raw, _ := json.Marshal(struct {
			APS     struct{}  `json:"aps"`
			ID      string    `json:"incomingId"`
			Tag     string    `json:"installationTag"`
			Expires time.Time `json:"expiresAt"`
		}{struct{}{}, r.ID, r.InstallationTag, r.ExpiresAt})
		return raw
	case AlarmPush:
		raw, _ := json.Marshal(map[string]any{"aps": map[string]int{"content-available": 1}, "installationTag": r.InstallationTag, "alarmSync": true})
		return raw
	}
	body := r.alertPayload(r.InstallationTag)
	if len(body) > 4096 {
		return nil
	}
	return body
}

func (r Request) WebPushPayload() []byte {
	return r.alertPayload("")
}

func (r Request) alertPayload(installationTag string) []byte {
	var payload struct {
		APS struct {
			Alert Alert `json:"alert"`
		} `json:"aps"`
		TargetKind      string `json:"targetKind"`
		NotificationID  string `json:"notificationId"`
		InstallationTag string `json:"installationTag,omitempty"`
	}
	payload.APS.Alert = r.Alert
	payload.TargetKind = "session"
	if r.TargetKind == "feed" {
		payload.TargetKind = "feed"
	}
	payload.NotificationID = r.ID
	payload.InstallationTag = installationTag
	body, _ := json.Marshal(payload)
	return body
}

type OutcomeKind string

const (
	Accepted     OutcomeKind = "accepted"
	Retry        OutcomeKind = "retry"
	InvalidToken OutcomeKind = "invalid_token"
	Rejected     OutcomeKind = "rejected"
	Suppressed   OutcomeKind = "suppressed"
)

type Outcome struct {
	Kind          OutcomeKind
	RetryAt       time.Time
	InvalidatedAt time.Time
}
