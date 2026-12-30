package contract

import (
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"slices"
	"strings"
)

type Mutation struct {
	ID               string `json:"id,omitempty"`
	ExpectedRevision *int64 `json:"expectedRevision,omitempty"`
}

func (m Mutation) Valid() bool {
	return (m.ID == "" || ValidID(m.ID)) && (m.ExpectedRevision == nil || *m.ExpectedRevision >= 0)
}

func (m Mutation) Matches(revision int64) bool {
	return m.ExpectedRevision == nil || *m.ExpectedRevision == revision
}

type PatchPost struct {
	Mutation
	Title *string `json:"title,omitempty"`
	Body  *string `json:"body,omitempty"`
}

func (p PatchPost) Normalize() (PatchPost, error) {
	if !p.Valid() || p.ID == "" || p.ExpectedRevision == nil || p.Title == nil && p.Body == nil {
		return PatchPost{}, recorderr.ErrInvalid
	}
	var err error
	p.Title, err = normalizePostField(p.Title, 200)
	if err != nil {
		return PatchPost{}, err
	}
	p.Body, err = normalizePostField(p.Body, 12_000)
	if err != nil {
		return PatchPost{}, err
	}
	return p, nil
}

func normalizePostField(value *string, limit int) (*string, error) {
	if value == nil {
		return nil, nil
	}
	text := strings.TrimSpace(*value)
	if !ValidText(text, limit) {
		return nil, recorderr.ErrInvalid
	}
	return &text, nil
}

type SeenRequest struct {
	ID      string   `json:"id,omitempty"`
	PostIDs []string `json:"postIds"`
}

func (r SeenRequest) Normalize() (SeenRequest, error) {
	if !validPostIDs(r.PostIDs) || r.ID != "" && !ValidID(r.ID) {
		return SeenRequest{}, recorderr.ErrInvalid
	}
	r.PostIDs = slices.Clone(r.PostIDs)
	slices.Sort(r.PostIDs)
	return r, nil
}

type OrderRequest struct {
	Mutation
	PostIDs []string `json:"postIds"`
}

func (r OrderRequest) Valid() bool {
	return r.Mutation.Valid() && r.ID != "" && r.ExpectedRevision != nil && len(r.PostIDs) > 1 && validPostIDs(r.PostIDs)
}

func validPostIDs(ids []string) bool {
	if len(ids) == 0 || len(ids) > MaxPage {
		return false
	}
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if !ValidID(id) || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}

type MutationResult struct {
	Revision int64 `json:"revision"`
}
