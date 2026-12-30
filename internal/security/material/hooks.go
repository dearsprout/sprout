package material

import (
	"context"
	contract "github.com/dearsprout/sprout/internal/security/review"
	"sync"
)

// MaterialPolicy keeps source-specific trust envelopes and product wording out
// of Harness. Only the host may designate a control envelope as first party.
type MaterialPolicy interface {
	Capture(context.Context) (context.Context, error)
	Split(tool, text string) (external, receipt string, ok bool)
	Source(tool string, sourceURLs []string, quoted bool) contract.ExternalSource
	Quarantined(context.Context) string
	Notice(context.Context, string) string
}
type cache struct {
	mu     sync.Mutex
	values map[[32]byte]string
}

func (c *cache) Get(k [32]byte) (string, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.values[k]
	return v, ok
}
func (c *cache) Put(k [32]byte, v string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.values) >= 256 {
		clear(c.values)
	}
	c.values[k] = v
}
func WithScope(ctx context.Context) context.Context {
	return contract.WithCache(ctx, &cache{values: map[[32]byte]string{}})
}
func reviewInputs(ctx context.Context, s contract.ContentReviewer, texts []string) error {
	for _, t := range texts {
		if err := contract.RequirePass(s.ReviewInput(ctx, contract.ContentInput{Text: t})); err != nil {
			return err
		}
	}
	return nil
}
func reviewGenerated(ctx context.Context, s contract.ContentReviewer, q string, texts []string, reasoning bool) error {
	for _, t := range texts {
		if err := contract.RequirePass(s.ReviewGenerated(ctx, contract.GeneratedInput{Question: q, Text: t, Reasoning: reasoning})); err != nil {
			return err
		}
	}
	return nil
}
func reviewEmbedded(ctx context.Context, s contract.InjectionReviewer, texts []contract.ExternalInput) error {
	for _, t := range texts {
		if err := contract.RequirePass(s.ReviewExternal(ctx, t)); err != nil {
			return err
		}
	}
	return nil
}
