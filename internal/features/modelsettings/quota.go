package modelsettings

import (
	"context"
	"sync"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

type QuotaReader func(ctx context.Context, key string) data.Quota

type quotaEntry struct {
	mu     sync.Mutex
	key    string
	result data.Quota
}

func (s *Service) Quota(ctx context.Context, id string, refresh bool) (data.Quota, error) {
	cfg := s.source.Current()
	a, err := cfg.account(id)
	if err != nil {
		return data.Quota{}, err
	}
	started := time.Now()
	if !a.Quota {
		return data.Quota{Status: "unsupported", Reason: "该厂商不支持使用模型密钥查询额度", Windows: []data.Window{}, FetchedAt: started.UTC()}, nil
	}
	key := cfg.Connections[id].APIKey
	if key == "" {
		return data.Quota{Status: "unauthorized", Reason: "需要 MiniMax 订阅密钥", Windows: []data.Window{}, FetchedAt: started.UTC()}, nil
	}
	s.mu.Lock()
	entry := s.quotas[id]
	if entry == nil || entry.key != key {
		entry = &quotaEntry{key: key}
		s.quotas[id] = entry
	}
	s.mu.Unlock()
	entry.mu.Lock()
	defer entry.mu.Unlock()
	if started.Sub(entry.result.FetchedAt) >= 5*time.Minute || refresh && !started.Before(entry.result.FetchedAt) {
		query, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		q := s.readQuota(query, key)
		if ctx.Err() != nil {
			return data.Quota{}, ctx.Err()
		}
		q.FetchedAt = time.Now().UTC()
		if q.Windows == nil {
			q.Windows = []data.Window{}
		}
		entry.result = q
	}
	return entry.result, nil
}
