// Package channels describes the message transports registered by a Sprout instance.
package channels

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

var (
	ErrUnavailable = errors.New("channel status unavailable")
	ErrNotFound    = errors.New("channel not found")
)

type Status string

const (
	Unlinked    Status = "unlinked"
	LinkPending Status = "link_pending"
	Linked      Status = "linked"
	Unavailable Status = "unavailable"
)

type ConnectionState string

const (
	Connected    ConnectionState = "connected"
	Reconnecting ConnectionState = "reconnecting"
)

type Snapshot struct {
	Status          Status
	ConnectionState ConnectionState
}

type Registration struct {
	ID           string
	Name         string
	Description  string
	ReadStatus   func(context.Context) (Status, error)
	ReadSnapshot func(context.Context) (Snapshot, error)
}

type Entry struct {
	ID              string          `json:"id"`
	Name            string          `json:"name"`
	Description     string          `json:"description"`
	Status          Status          `json:"status"`
	Available       bool            `json:"available"`
	ConnectionState ConnectionState `json:"connectionState,omitempty"`
}

// Catalog holds the instance's configured adapters. Its zero value is empty.
type Catalog struct {
	items []Registration
}

var validID = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,127}$`)

func New(registrations ...Registration) (*Catalog, error) {
	items := slices.Clone(registrations)
	slices.SortFunc(items, func(a, b Registration) int { return strings.Compare(a.ID, b.ID) })
	for i, item := range items {
		hasStatus, hasSnapshot := item.ReadStatus != nil, item.ReadSnapshot != nil
		if !validID.MatchString(item.ID) || strings.TrimSpace(item.Name) == "" || hasStatus == hasSnapshot {
			return nil, fmt.Errorf("invalid channel registration at index %d", i)
		}
		if i > 0 && items[i-1].ID == item.ID {
			return nil, fmt.Errorf("channel %q registered more than once", item.ID)
		}
	}
	return &Catalog{items: items}, nil
}

func (c *Catalog) List(ctx context.Context) ([]Entry, error) {
	result := make([]Entry, 0, len(c.items))
	for _, item := range c.items {
		entry, err := item.read(ctx)
		if err != nil {
			return nil, err
		}
		result = append(result, entry)
	}
	return result, nil
}

func (c *Catalog) Get(ctx context.Context, id string) (Entry, error) {
	i, found := slices.BinarySearchFunc(c.items, id, func(item Registration, id string) int {
		return strings.Compare(item.ID, id)
	})
	if !found {
		return Entry{}, ErrNotFound
	}
	return c.items[i].read(ctx)
}

func (r Registration) read(ctx context.Context) (Entry, error) {
	var snapshot Snapshot
	var err error
	if r.ReadSnapshot != nil {
		snapshot, err = r.ReadSnapshot(ctx)
	} else {
		snapshot.Status, err = r.ReadStatus(ctx)
	}
	if err != nil {
		return Entry{}, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	if state := snapshot.ConnectionState; state != "" &&
		(snapshot.Status != Linked || (state != Connected && state != Reconnecting)) {
		return Entry{}, ErrUnavailable
	}
	switch snapshot.Status {
	case Unlinked, LinkPending, Linked, Unavailable:
		return Entry{
			ID: r.ID, Name: r.Name, Description: r.Description, Status: snapshot.Status,
			Available: snapshot.Status != Unavailable, ConnectionState: snapshot.ConnectionState,
		}, nil
	default:
		return Entry{}, ErrUnavailable
	}
}
