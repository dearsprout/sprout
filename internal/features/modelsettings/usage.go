package modelsettings

import (
	"context"
	"log/slog"
	"slices"
	"strings"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	user "github.com/dearsprout/sprout/internal/features/usercontext/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type UsageRepository interface {
	AddModelUsage(context.Context, data.Hour) error
	ModelUsage(context.Context, []string, time.Time) ([]data.Hour, *time.Time, error)
	UserTimeZone(context.Context) (user.TimeZone, error)
}

// Record after delivery of the last delta. A canceled call may still have billed tokens.
func UsageObserver(store UsageRepository, log *slog.Logger) llm.Observer {
	return func(c llm.Call) {
		h := data.Hour{Start: time.Now().UTC().Truncate(time.Hour), Provider: c.Provider, Model: c.Model, Category: c.Category,
			Counts: data.Counts{Calls: 1, InputTokens: int64(c.Usage.InputTokens), CachedInputTokens: int64(c.Usage.CachedInputTokens), OutputTokens: int64(c.Usage.OutputTokens), ReasoningTokens: int64(c.Usage.ReasoningTokens)}}
		if c.Failed {
			h.Failed = 1
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if err := store.AddModelUsage(ctx, h); err != nil {
			log.Warn("写入模型用量失败")
		}
	}
}

type Usage struct {
	Days     int            `json:"days"`
	TimeZone string         `json:"timeZone"`
	Since    *time.Time     `json:"startedAt,omitempty"`
	Accounts []AccountUsage `json:"accounts"`
}
type AccountUsage struct {
	ID string `json:"id"`
	data.Counts
	Models []ModelUsage `json:"models"`
	Daily  []DailyUsage `json:"daily"`
}
type ModelUsage struct {
	ID string `json:"id"`
	data.Counts
}
type DailyUsage struct {
	Date         string `json:"date"`
	Calls        int64  `json:"calls"`
	InputTokens  int64  `json:"inputTokens"`
	OutputTokens int64  `json:"outputTokens"`
}

func add(dst *data.Counts, c data.Counts) {
	dst.Calls += c.Calls
	dst.Failed += c.Failed
	dst.InputTokens += c.InputTokens
	dst.CachedInputTokens += c.CachedInputTokens
	dst.OutputTokens += c.OutputTokens
	dst.ReasoningTokens += c.ReasoningTokens
}

func (s *Service) Usage(ctx context.Context, days int) (Usage, error) {
	if days != 7 && days != 30 {
		return Usage{}, recorderr.ErrInvalid
	}
	zone, err := s.usage.UserTimeZone(ctx)
	if err != nil {
		return Usage{}, err
	}
	loc, err := time.LoadLocation(zone.TimeZone)
	if err != nil {
		return Usage{}, err
	}
	now := time.Now().In(loc)
	first := time.Date(now.Year(), now.Month(), now.Day()+1-days, 0, 0, 0, 0, loc)
	accounts := s.source.Current().Accounts
	ids := []string{}
	for _, a := range accounts {
		ids = append(ids, a.ProviderIDs...)
	}
	hours, since, err := s.usage.ModelUsage(ctx, ids, first.UTC())
	if err != nil {
		return Usage{}, err
	}
	return aggregate(accounts, hours, first, days, since), nil
}

func aggregate(accounts []Account, hours []data.Hour, first time.Time, days int, since *time.Time) Usage {
	out := Usage{Days: days, TimeZone: first.Location().String(), Since: since, Accounts: make([]AccountUsage, len(accounts))}
	byProvider := map[string]*AccountUsage{}
	dates := map[string]int{}
	for i, a := range accounts {
		u := &out.Accounts[i]
		u.ID = a.ID
		u.Models = []ModelUsage{}
		for _, id := range a.ProviderIDs {
			byProvider[id] = u
		}
		for d := 0; d < days; d++ {
			date := first.AddDate(0, 0, d).Format(time.DateOnly)
			dates[date] = d
			u.Daily = append(u.Daily, DailyUsage{Date: date})
		}
	}
	for _, h := range hours {
		u := byProvider[h.Provider]
		d, ok := dates[h.Start.In(first.Location()).Format(time.DateOnly)]
		if !ok || u == nil {
			continue
		}
		add(&u.Counts, h.Counts)
		day := &u.Daily[d]
		day.Calls += h.Calls
		day.InputTokens += h.InputTokens
		day.OutputTokens += h.OutputTokens
		i := slices.IndexFunc(u.Models, func(m ModelUsage) bool { return m.ID == h.Model })
		if i < 0 {
			i = len(u.Models)
			u.Models = append(u.Models, ModelUsage{ID: h.Model})
		}
		add(&u.Models[i].Counts, h.Counts)
	}
	for _, u := range out.Accounts {
		slices.SortFunc(u.Models, func(a, b ModelUsage) int { return strings.Compare(a.ID, b.ID) })
	}
	return out
}
