package model

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

// https://platform.minimax.cn/docs/m-plan/usage-rules.md
const remainsURL = "https://api.minimax.cn/backend/account/token_plan/remains_percent"

func MiniMaxQuota(transport func(*url.URL) *http.Transport) func(context.Context, string) data.Quota {
	endpoint, _ := url.Parse(remainsURL)
	client := &http.Client{Transport: transport(endpoint), Timeout: 6 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return func(ctx context.Context, key string) data.Quota {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, remainsURL, nil)
		if err != nil {
			return quotaFailure(false)
		}
		req.Header.Set("Authorization", "Bearer "+key)
		resp, err := client.Do(req)
		if err != nil {
			return quotaFailure(false)
		}
		defer resp.Body.Close()
		if resp.StatusCode != http.StatusOK {
			return quotaFailure(resp.StatusCode == 401 || resp.StatusCode == 403)
		}
		const limit = 64 << 10
		body, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
		if err != nil || len(body) > limit {
			return quotaFailure(false)
		}
		return parseQuota(body)
	}
}

func quotaFailure(auth bool) data.Quota {
	if auth {
		return data.Quota{Status: "unauthorized", Reason: "请使用有效的 MiniMax 订阅密钥"}
	}
	return data.Quota{Status: "failed", Reason: "暂时无法读取 MiniMax 额度"}
}

func parseQuota(body []byte) data.Quota {
	var response struct {
		Base struct {
			Code *int `json:"status_code"`
		} `json:"base_resp"`
		Pools []struct {
			Name           string `json:"model_name"`
			Interval       string `json:"current_interval_used_percent"`
			IntervalStatus int    `json:"current_interval_status"`
			End            int64  `json:"end_time"`
			Week           string `json:"current_weekly_used_percent"`
			WeekStatus     int    `json:"current_weekly_status"`
			WeekEnd        int64  `json:"weekly_end_time"`
		} `json:"model_remains"`
	}
	if json.Unmarshal(body, &response) != nil || response.Base.Code == nil {
		return quotaFailure(false)
	}
	if code := *response.Base.Code; code != 0 {
		return quotaFailure(code == 1003 || code == 1016)
	}
	for _, pool := range response.Pools {
		if pool.Name != "general" {
			continue
		}
		interval, ok := quotaWindow("interval", pool.Interval, pool.IntervalStatus, pool.End)
		if !ok {
			return quotaFailure(false)
		}
		week, ok := quotaWindow("week", pool.Week, pool.WeekStatus, pool.WeekEnd)
		if !ok {
			return quotaFailure(false)
		}
		return data.Quota{Status: "ok", Windows: []data.Window{interval, week}}
	}
	return quotaFailure(false)
}

func quotaWindow(id, percent string, status int, end int64) (data.Window, bool) {
	w := data.Window{ID: id}
	switch status {
	case 1:
		w.State = "active"
	case 2:
		w.State = "exhausted"
	case 3:
		w.State = "unlimited"
	default:
		return w, false
	}
	if percent != "" || status != 3 {
		n, ok := strings.CutSuffix(percent, "%")
		used, err := strconv.ParseFloat(n, 64)
		if !ok || err != nil || math.IsNaN(used) || used < 0 || used > 100 {
			return w, false
		}
		w.UsedPercent = used
	}
	if end > 0 {
		t := time.UnixMilli(end).UTC()
		if t.Year() > 9999 {
			return w, false
		}
		w.ResetsAt = &t
	}
	return w, end >= 0
}
