package tools

import (
	"time"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

// Keep list and search results small. Only feed.get_post needs the full post.
type unitSummary struct {
	ID           string             `json:"id"`
	LocalDay     string             `json:"localDay"`
	Origin       string             `json:"origin"`
	Kicker       string             `json:"kicker,omitempty"`
	Category     string             `json:"category,omitempty"`
	Title        string             `json:"title"`
	Summary      string             `json:"summary"`
	PostRevision int64              `json:"postRevision"`
	Reaction     *feeddata.Reaction `json:"reaction,omitempty"`
	Actionable   bool               `json:"actionable,omitempty"`
	ActBy        *time.Time         `json:"actBy,omitempty"`
}

func summarizeUnit(post feeddata.Post, day string) unitSummary {
	return unitSummary{
		ID: post.ID, LocalDay: day, Origin: post.Origin, Kicker: post.Kicker,
		Category: post.Category, Title: post.Title, Summary: post.Summary(80),
		PostRevision: post.PostRevision, Reaction: post.Reaction, Actionable: post.Actionable, ActBy: post.ActBy,
	}
}

func compactSnapshot(page feeddata.Snapshot, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	location, err := time.LoadLocation(page.TimeZone)
	if err != nil {
		return nil, err
	}
	posts := make([]unitSummary, len(page.Posts))
	for i, post := range page.Posts {
		posts[i] = summarizeUnit(post, post.PublishedAt.In(location).Format(time.DateOnly))
	}
	return struct {
		Posts         []unitSummary `json:"posts"`
		Revision      int64         `json:"revision"`
		OrderRevision int64         `json:"orderRevision"`
		NextCursor    string        `json:"nextCursor,omitempty"`
	}{posts, page.Revision, page.OrderRevision, page.NextCursor}, nil
}

func compactReading(page feeddata.ReadingPage, err error) (any, error) {
	if err != nil {
		return nil, err
	}
	summarize := func(posts []feeddata.ReadingPost) []unitSummary {
		result := make([]unitSummary, len(posts))
		for i, post := range posts {
			result[i] = summarizeUnit(post.Post, post.LocalDay)
		}
		return result
	}
	return struct {
		OrderRevision int64                `json:"orderRevision"`
		View          feeddata.ReadingView `json:"view"`
		Posts         []unitSummary        `json:"posts"`
		NewPosts      []unitSummary        `json:"newPosts"`
		NewThrough    int64                `json:"newThrough"`
		NextAfter     int64                `json:"nextAfter,omitempty"`
	}{page.OrderRevision, page.View, summarize(page.Posts), summarize(page.NewPosts), page.NewThrough, page.NextAfter}, nil
}
