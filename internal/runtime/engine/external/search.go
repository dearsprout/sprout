package external

import (
	"context"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

// SearchDriver runs a single retrieval without access to the calling thread.
type SearchDriver interface {
	Search(context.Context, SearchRequest) (SearchResponse, error)
}

type SearchRequest struct {
	Model, System string
	Query         SearchQuery
}

type SearchQuery struct {
	Query           string    `json:"query"`
	Language        string    `json:"language_code,omitempty"`
	Since           time.Time `json:"since,omitzero"`
	Until           time.Time `json:"until,omitzero"`
	TimeSensitivity string    `json:"time_sensitivity,omitempty"`
	Limit           int       `json:"limit"`
}

type SearchResult struct {
	Title       string `json:"title"`
	URL         string `json:"url"`
	PublishedAt string `json:"published_at"`
	Snippet     string `json:"snippet"`
}

// A failed or cancelled turn may already have reported billable usage.
type SearchResponse struct {
	Results       []SearchResult
	ModelResults  int // Before checking source URLs, fields and the request limit.
	SearchActions int // Completed search actions, excluding page opens and finds.
	Submitted     bool
	Usage         llm.Usage
}

const SearchInvalid Failure = "invalid_search_response"
