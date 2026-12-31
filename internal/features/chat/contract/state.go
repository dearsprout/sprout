package contract

import (
	"encoding/json"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	"time"
)

type SessionKind string

const (
	SessionChat     SessionKind = "chat"
	SessionApp      SessionKind = "app"
	SessionSideChat SessionKind = "side_chat"
)

func (k SessionKind) Valid() bool {
	switch k {
	case SessionChat, SessionApp, SessionSideChat:
		return true
	default:
		return false
	}
}

type SessionMode string

const (
	SessionFresh SessionMode = "fresh"
	SessionFork  SessionMode = "fork"
)

type SessionInput struct {
	ID              string      `json:"id"`
	Title           string      `json:"title"`
	Kind            SessionKind `json:"kind"`
	Mode            SessionMode `json:"mode"`
	SourceSessionID string      `json:"sourceSessionId"`
	SourceMessageID string      `json:"sourceMessageId"`
}

type SessionLastMessage struct {
	Text      string    `json:"text"`
	FromUser  bool      `json:"fromUser"`
	CreatedAt time.Time `json:"createdAt"`
}

// AppIcon is the current authenticated resource projected for clients.
type AppIcon struct {
	URL  string `json:"url"`
	ETag string `json:"etag"`
}

type Session struct {
	Icon            *AppIcon            `json:"icon"`
	Page            string              `json:"page,omitempty"`
	LastMessage     *SessionLastMessage `json:"lastMessage"`
	ID              string              `json:"id"`
	Title           string              `json:"title"`
	CreatedAt       time.Time           `json:"createdAt"`
	UpdatedAt       time.Time           `json:"updatedAt"`
	Kind            SessionKind         `json:"kind"`
	IsPrimary       bool                `json:"isPrimary"`
	Archived        bool                `json:"archived"`
	Pinned          bool                `json:"pinned"`
	Mode            SessionMode         `json:"mode,omitempty"`
	SourceSessionID string              `json:"sourceSessionId,omitempty"`
	SourceMessageID string              `json:"sourceMessageId,omitempty"`
}

type VoiceMessage struct {
	CallID   string `json:"callId"`
	Status   string `json:"status"`
	Revision int64  `json:"revision"`
}

type Message struct {
	DeliveryPart bool                     `json:"deliveryPart,omitempty"`
	OriginRun    string                   `json:"-"`
	Voice        *VoiceMessage            `json:"voice,omitempty"`
	ID           string                   `json:"id"`
	Seq          int64                    `json:"seq"`
	Role         string                   `json:"role"`
	Text         string                   `json:"text"`
	QuickReplies *QuickReplies            `json:"quickReplies,omitempty"`
	ReplyTo      *ReplyTo                 `json:"replyTo,omitempty"`
	Cards        []Card                   `json:"cards,omitempty"`
	Attachments  []artifactsdata.Artifact `json:"attachments,omitempty"`
	Reactions    []MessageReaction        `json:"reactions,omitempty"`
	Deleted      bool                     `json:"deleted,omitempty"`
	Inherited    bool                     `json:"inherited"`
	CreatedAt    time.Time                `json:"createdAt"`
	TurnState    string                   `json:"-"`

	ReplyAttachment artifactsdata.Artifact `json:"-"`
}

type Event struct {
	Seq       int64           `json:"seq"`
	WorkID    string          `json:"workId,omitempty"`
	Type      string          `json:"type"`
	Data      json.RawMessage `json:"data,omitempty"`
	CreatedAt time.Time       `json:"createdAt"`
}
