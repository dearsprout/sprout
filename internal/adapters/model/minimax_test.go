package model

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

type quotaTransport func(*http.Request) *http.Response

func (f quotaTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req), nil }

func TestMiniMaxQuota(t *testing.T) {
	const key = "sk-local-secret"
	const ok = `{"base_resp":{"status_code":0},"model_remains":[{"model_name":"general","current_interval_used_percent":"8%","current_interval_status":1,"end_time":1796731215319,"current_weekly_used_percent":"100%","current_weekly_status":2,"weekly_end_time":1797274352477}]}`
	for _, tc := range []struct {
		status     int
		body, want string
	}{
		{200, ok, "ok"},
		{200, strings.Replace(ok, `"current_interval_status":1`, `"current_interval_status":3`, 1), "ok"},
		{200, `{"base_resp":{"status_code":1003}}`, "unauthorized"},
		{200, `{"base_resp":{"status_code":1016}}`, "unauthorized"},
		{200, `{"base_resp":{"status_code":42,"status_msg":"sk-local-secret"}}`, "failed"},
		{200, `{}`, "failed"}, {200, strings.Replace(ok, "8%", "NaN%", 1), "failed"},
		{200, strings.Replace(ok, "8%", "108%", 1), "failed"},
		{200, strings.Replace(ok, `"current_interval_status":1`, `"current_interval_status":4`, 1), "failed"},
		{200, ok + strings.Repeat(" ", 65536), "failed"}, {302, "", "failed"}, {401, key, "unauthorized"}, {403, "", "unauthorized"}, {503, "", "failed"},
	} {
		calls := 0
		read := MiniMaxQuota(func(u *url.URL) *http.Transport {
			if u.Host != "api.minimax.cn" {
				t.Fatal("unexpected destination")
			}
			tr := &http.Transport{}
			tr.RegisterProtocol("https", quotaTransport(func(r *http.Request) *http.Response {
				calls++
				if r.Method != "GET" || r.URL.String() != "https://api.minimax.cn/backend/account/token_plan/remains_percent" || r.Header.Get("Authorization") != "Bearer "+key {
					t.Error("wrong quota request")
				}
				return &http.Response{StatusCode: tc.status, Body: io.NopCloser(strings.NewReader(tc.body)), Header: http.Header{"Location": []string{"https://other.invalid/"}}}
			}))
			return tr
		})
		q := read(t.Context(), key)
		raw, err := json.Marshal(q)
		if err != nil || q.Status != tc.want || q.Status != "ok" && q.Reason == "" || strings.Contains(string(raw), key) || calls != 1 {
			t.Fatal("incorrect or unsafe quota status", q.Status, tc.want, calls)
		}
		if q.Status == "ok" {
			if len(q.Windows) != 2 || q.Windows[0].ID != "interval" || q.Windows[0].UsedPercent != 8 || q.Windows[0].ResetsAt.UnixMilli() != 1796731215319 || q.Windows[1].ID != "week" || q.Windows[1].State != "exhausted" || q.Windows[1].ResetsAt.UnixMilli() != 1797274352477 {
				t.Fatal(q)
			}
			if tc.body == ok && q.Windows[0].State != "active" || tc.body != ok && q.Windows[0].State != "unlimited" {
				t.Fatal(q)
			}
		}
	}
}
