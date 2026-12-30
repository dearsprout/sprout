package connector

import (
	"context"
	"errors"
	"time"
)

var (
	ErrNotFound    = errors.New("connector resource not found")
	ErrUnavailable = errors.New("connector status is unavailable")
)

type ManagementKind string

const (
	Auth       ManagementKind = "auth"
	PolicyOnly ManagementKind = "policy_only"
)

type ConnectionState string

const (
	Connected    ConnectionState = "connected"
	Disconnected ConnectionState = "disconnected"
	ComingSoon   ConnectionState = "coming_soon"
)

type AccessState string

const (
	Granted AccessState = "granted"
	Missing AccessState = "missing"
	Unknown AccessState = "unknown"
)

type Definition struct {
	ID                       string         `json:"id"`
	Name                     string         `json:"name"`
	Description              string         `json:"description"`
	ManagementKind           ManagementKind `json:"managementKind"`
	SupportsMultipleAccounts bool           `json:"supportsMultipleAccounts"`
	Methods                  []Method       `json:"methods"`
	Category                 *Category      `json:"category,omitempty"`
	Featured                 bool           `json:"featured,omitempty"`
}

// Match lets discovery probe only the results allowed for the current task.
type Match struct {
	Definition
	Read func(context.Context) (Entry, error)
}

type Category struct {
	ID    string `json:"id"`
	Title string `json:"title"`
}

type Method struct {
	BackgroundRead bool     `json:"-"`
	ID             string   `json:"id"`
	Name           string   `json:"name"`
	RequiredScopes []string `json:"requiredScopes"`
}

type Account struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	IsDefault   bool   `json:"isDefault"`
	NeedsReauth bool   `json:"needsReauth"`
}

// ScopeSet describes access as observed by the connector's status source.
type ScopeSet struct {
	Known  bool
	Scopes []string
}

type LinkedAccount struct {
	Account
	Grants ScopeSet
}

type Icon struct {
	URL     string `json:"url"`
	DarkURL string `json:"darkUrl,omitempty"`
}

type Installation struct {
	Name  string `json:"name"`
	State string `json:"state"`
	Error string `json:"error,omitempty"`
}

type Entry struct {
	Installation *Installation `json:"installation,omitempty"`
	Connection   Connection    `json:"connection"`
	LastSyncedAt *time.Time    `json:"lastSyncedAt,omitempty"`
	Definition
	Icon              Icon            `json:"icon"`
	State             ConnectionState `json:"state"`
	Available         bool            `json:"available"`
	NeedsReauth       bool            `json:"needsReauth"`
	UnavailableReason string          `json:"unavailableReason,omitempty"`
	AllowedActions    []string        `json:"allowedActions"`
}

type Access struct {
	Status         AccessState `json:"status"`
	RequiredScopes []string    `json:"requiredScopes"`
	GrantedScopes  *[]string   `json:"grantedScopes,omitempty"`
	AccountID      string      `json:"accountId,omitempty"`
}
