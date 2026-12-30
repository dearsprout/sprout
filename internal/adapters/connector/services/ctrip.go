package services

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func (p *Client) Travel(ctx context.Context, secret, query string) (json.RawMessage, error) {
	raw, err := p.request(ctx, "POST", "https://wendao-skill-prod.ctrip.com/skill/query", nil, map[string]string{"token": secret, "query": query}, "")
	if err != nil {
		return nil, err
	}
	text := strings.TrimSpace(string(raw))
	if text == "" || strings.HasPrefix(text, "<") {
		return nil, cc.ErrProviderUnreachable
	}
	if strings.Contains(text, secret) {
		return nil, cc.ErrResponseWithheld
	}
	lower := strings.ToLower(text)
	if strings.Contains(lower, "token") || strings.Contains(lower, "未授权") || strings.Contains(lower, "认证失败") || strings.Contains(lower, "鉴权失败") || strings.Contains(lower, "unauthorized") {
		return nil, cc.ErrCredentialRejected
	}
	if json.Valid(raw) {
		return nil, cc.ErrProviderUnreachable
	}
	when := time.Now().UTC()
	runes := []rune(text)
	return json.Marshal(map[string]any{"markdown": string(runes[:min(14000, len(runes))]), "truncated": len(runes) > 14000, "queriedAt": when, "notice": "价格和余票截至查询时间，以携程页面为准。"})
}
