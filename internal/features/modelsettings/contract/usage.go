package contract

import "time"

type Counts struct {
	Calls             int64 `json:"calls"`
	Failed            int64 `json:"failed"`
	InputTokens       int64 `json:"inputTokens"`
	CachedInputTokens int64 `json:"cachedInputTokens"`
	OutputTokens      int64 `json:"outputTokens"`
	ReasoningTokens   int64 `json:"reasoningTokens"`
}

type Hour struct {
	Start                     time.Time
	Provider, Model, Category string
	Counts
}
