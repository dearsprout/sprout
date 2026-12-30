package settings

import (
	"context"

	"encoding/json"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

func (s *SettingsStore) AddModelUsage(ctx context.Context, h data.Hour) error {
	if h.Category == "" {
		h.Category = "unclassified"
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		_, err := tx.ExecContext(ctx, `INSERT INTO model_usage_hours
 (provider_id,hour_start_at,model_id,category,call_count,failure_count,input_token_count,cached_input_token_count,output_token_count,reasoning_token_count)
 VALUES (?,?,?,?,?,?,?,?,?,?)
 ON CONFLICT(provider_id,hour_start_at,model_id,category) DO UPDATE SET
 call_count=call_count+excluded.call_count, failure_count=failure_count+excluded.failure_count,
 input_token_count=input_token_count+excluded.input_token_count, cached_input_token_count=cached_input_token_count+excluded.cached_input_token_count,
 output_token_count=output_token_count+excluded.output_token_count, reasoning_token_count=reasoning_token_count+excluded.reasoning_token_count`,
			h.Provider, common.TimeBind(h.Start), h.Model, h.Category, h.Calls, h.Failed, h.InputTokens, h.CachedInputTokens, h.OutputTokens, h.ReasoningTokens)
		return err
	})
}

func (s *SettingsStore) ModelUsage(ctx context.Context, ids []string, from time.Time) ([]data.Hour, *time.Time, error) {
	providers, err := json.Marshal(ids)
	if err != nil {
		return nil, nil, err
	}
	const active = ` FROM model_usage_hours WHERE provider_id IN (SELECT value FROM json_each(?))`
	var first common.Time
	if err = s.Pool.QueryRowContext(ctx, `SELECT min(hour_start_at)`+active, string(providers)).Scan(&first); err != nil || !first.Valid {
		return nil, nil, err
	}
	since := first.Time
	rows, err := s.Pool.QueryContext(ctx, `SELECT hour_start_at, provider_id, model_id, sum(call_count), sum(failure_count),
 sum(input_token_count), sum(cached_input_token_count), sum(output_token_count), sum(reasoning_token_count)`+active+`
 AND hour_start_at >= ? GROUP BY hour_start_at, provider_id, model_id`, string(providers), common.TimeBind(from))
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var result []data.Hour
	for rows.Next() {
		var h data.Hour

		if err = rows.Scan(common.TimeInto(&h.Start), &h.Provider, &h.Model, &h.Calls, &h.Failed, &h.InputTokens, &h.CachedInputTokens, &h.OutputTokens, &h.ReasoningTokens); err != nil {
			return nil, nil, err
		}

		result = append(result, h)
	}
	return result, &since, rows.Err()
}
