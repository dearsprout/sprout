package contract

import (
	"context"
	"errors"
	"github.com/coder/websocket"
	"time"
)

type Reservation interface {
	Release()
	Commit(context.Context) (Stream, error)
}
type Stream interface{ Serve(*websocket.Conn) }

var (
	ErrUnavailable  = errors.New("realtime audio unavailable")
	ErrInvalid      = errors.New("invalid voice call request")
	ErrNotFound     = errors.New("voice call not found")
	ErrConflict     = errors.New("voice call already admitted or attached")
	ErrUnauthorized = errors.New("invalid voice media token")
	ErrCapacity     = errors.New("voice call capacity reached")
)

type Mode string

const (
	ModeVAD    Mode = "vad"
	ModeManual Mode = "manual"
)

type Status string

const (
	WaitingForMedia Status = "waiting_for_media"
	Connecting      Status = "connecting"
	Active          Status = "active"
	Ended           Status = "ended"
	Failed          Status = "failed"
)

type Capabilities struct {
	ContextAvailable      bool   `json:"contextAvailable"`
	TranscriptPersistence bool   `json:"transcriptPersistence"`
	Available             bool   `json:"available"`
	Reason                string `json:"reason,omitempty"`
	Transport             string `json:"transport"`
	Protocol              string `json:"protocol"`
	Encoding              string `json:"encoding"`
	SampleRate            int    `json:"sampleRate"`
	Channels              int    `json:"channels"`
	MaxInputBytes         int    `json:"maxInputBytes"`
}

type StartRequest struct {
	Incoming       *Incoming `json:"-"`
	ID             string    `json:"id,omitempty"`
	Mode           Mode      `json:"mode,omitempty"`
	InstallationID string    `json:"-"` // Verified by the same transport check as chat submissions.
}

type Call struct {
	IncomingID       string     `json:"incomingId,omitempty"`
	ID               string     `json:"id"`
	SessionID        string     `json:"sessionId"`
	Status           Status     `json:"status"`
	Mode             Mode       `json:"mode"`
	Reason           string     `json:"reason,omitempty"`
	Voice            string     `json:"voice,omitempty"`
	ModelID          string     `json:"modelId,omitempty"`
	SupportsTruncate bool       `json:"supportsTruncate"`
	Revision         int64      `json:"revision"`
	CreatedAt        time.Time  `json:"createdAt"`
	UpdatedAt        time.Time  `json:"updatedAt"`
	EndedAt          *time.Time `json:"endedAt,omitempty"`
}

type StartResult struct {
	Call                Call       `json:"call"`
	MediaToken          string     `json:"mediaToken,omitempty"`
	MediaTokenExpiresAt *time.Time `json:"mediaTokenExpiresAt,omitempty"`
}

const (
	Protocol            = "sprout.voice.v1"
	TokenProtocolPrefix = "sprout.voice.token."
)
