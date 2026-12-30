package contract

import (
	"time"
)

type ReadingView struct {
	ID        string    `json:"id"`
	TimeZone  string    `json:"timeZone"`
	Ranked    bool      `json:"ranked"`
	Revision  int64     `json:"revision"`
	OpenedAt  time.Time `json:"openedAt"`
	ExpiresAt time.Time `json:"expiresAt"`
}

type ReadingPost struct {
	Post
	LocalDay string `json:"localDay"`
}

type ReadingPage struct {
	OrderRevision int64         `json:"orderRevision"`
	View          ReadingView   `json:"view"`
	Posts         []ReadingPost `json:"posts"`
	NewPosts      []ReadingPost `json:"newPosts"`
	NewThrough    int64         `json:"newThrough"`
	NextAfter     int64         `json:"nextAfter,omitempty"`
}

type ReadingMove struct {
	Mutation
	PostID   string `json:"postId"`
	Position int    `json:"position"` // One-based position among visible pre-existing posts on the selected local day.
}

func (m ReadingMove) Valid() bool {
	return m.Mutation.Valid() && m.ID != "" && m.ExpectedRevision != nil && ValidID(m.PostID) && m.Position > 0
}
