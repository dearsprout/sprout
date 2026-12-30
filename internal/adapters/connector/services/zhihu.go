package services

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type quotaItem struct {
	APIID          string
	RemainingQuota int64
}

func (z *Client) Quota(ctx context.Context, secret string) ([]quotaItem, error) {
	var items []quotaItem
	err := z.get(ctx, "quota", secret, &items)
	if err == nil && items == nil {
		err = cc.ErrProviderUnreachable
	}
	return items, err
}
func (z *Client) get(ctx context.Context, path, secret string, out any) error {
	if z.HTTP.Transport == nil {
		return cc.ErrProviderUnreachable
	}
	addr := "https://developer.zhihu.com/api/v1/" + path
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return cc.ErrProviderUnreachable
	}
	headers := map[string]string{"Content-Type": "application/json", "X-Request-Timestamp": strconv.FormatInt(time.Now().Unix(), 10)}
	if z.Screen != nil && z.Screen(ctx, addr, headers) != nil {
		return cc.ErrProviderUnreachable
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Authorization", "Bearer "+secret)
	res, err := z.HTTP.Do(req)
	if err != nil {
		return cc.ErrProviderUnreachable
	}
	defer res.Body.Close()
	if res.StatusCode == 401 {
		return cc.ErrCredentialRejected
	}
	if res.StatusCode == 429 {
		return cc.ErrRateLimit
	}
	if res.StatusCode >= 500 {
		return cc.ErrProviderUnreachable
	}
	var envelope struct {
		Code *int
		Data json.RawMessage
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, (2<<20)+1))
	if err != nil || len(body) > 2<<20 || json.Unmarshal(body, &envelope) != nil || envelope.Code == nil {
		return cc.ErrProviderUnreachable
	}
	switch *envelope.Code {
	case 20001:
		return cc.ErrCredentialRejected
	case 30001:
		return cc.ErrRateLimit
	case 30002:
		return cc.ErrQuota
	case 10001:
		if path == "quota" {
			return fmt.Errorf("%w: 知乎额度查询被拒绝（10001），尚未请求内容", cc.ErrInvalidInvocation)
		}
		return cc.ErrInvalidInvocation
	case 0:
		if res.StatusCode == 200 && json.Unmarshal(envelope.Data, out) == nil {
			// Inspect before projection too. Truncation must never expose a prefix of an echoed secret.
			if echo, err := guard.ContainsSecret(envelope.Data, secret); err != nil || echo {
				return cc.ErrResponseWithheld
			}
			return nil
		}
	}
	return cc.ErrProviderUnreachable
}

var zhihuPaths = map[string]struct{ path, group string }{
	"search":           {"content/zhihu_search", "zhihu_search"},
	"hot_list":         {"content/hot_list", "hot_list"},
	"question_answers": {"content/question_answers", "question_discovery"},
	"collections":      {"user/collections", "user_data"},
	"favlists":         {"user/favlists", "user_data"},
	"favlist_contents": {"user/favlist_contents", "user_data"},
	"followees":        {"user/followees", "user_data"},
}

type zhihuPage struct {
	Items []struct {
		Title, AuthorName, Fullname, Summary, ContentText, Description, Headline, URL string
		Author                                                                        struct{ Name string }
		CreatedAt, CreateTime, EditTime, FavTime                                      int64
		UrlToken                                                                      json.RawMessage
	}
	Paging *struct {
		IsEnd      bool
		NextOffset json.RawMessage
	}
}

func (p zhihuPage) project(command string) (json.RawMessage, error) {
	if p.Items == nil {
		return nil, cc.ErrProviderUnreachable
	}
	items := []map[string]any{}
	for _, item := range p.Items[:min(50, len(p.Items))] {
		row := map[string]any{}
		for k, v := range map[string]string{
			"title":   guard.ShortText(200, item.Title, item.Fullname),
			"author":  guard.ShortText(100, item.AuthorName, item.Author.Name, item.Fullname),
			"summary": guard.ShortText(600, item.Summary, item.ContentText, item.Description, item.Headline),
		} {
			if v != "" {
				row[k] = v
			}
		}
		if u, err := url.Parse(item.URL); err == nil && len(item.URL) <= 1024 && u.Scheme == "https" && u.User == nil && (u.Host == "zhihu.com" || strings.HasSuffix(u.Host, ".zhihu.com")) {
			row["url"] = item.URL
		}
		for k, v := range map[string]int64{"createdAt": max(item.CreatedAt, item.CreateTime), "updatedAt": item.EditTime, "collectedAt": item.FavTime} {
			if v > 0 && v < 253402300800 {
				row[k] = time.Unix(v, 0).UTC()
			}
		}
		if command == "favlists" {
			if token, e := strconv.ParseInt(string(item.UrlToken), 10, 64); e == nil && token > 0 {
				row["favlistUrlToken"] = token
			}
		}
		items = append(items, row)
	}
	out := map[string]any{"items": items}
	if p.Paging != nil && !p.Paging.IsEnd {
		if n, err := strconv.ParseInt(strings.Trim(string(p.Paging.NextOffset), "\""), 10, 64); err == nil && n > 0 {
			out["nextOffset"] = n
		}
	}
	return json.Marshal(out)
}

func (z *Client) Zhihu(ctx context.Context, in Command, v auth.Credential) (json.RawMessage, error) {
	api, ok := zhihuPaths[in.Command]
	if !ok {
		return nil, cc.ErrInvalidInvocation
	}
	args := map[string]json.RawMessage{}
	if json.Unmarshal(in.Arguments, &args) != nil {
		return nil, cc.ErrInvalidInvocation
	}
	query := url.Values{}
	for key, raw := range args {
		switch key {
		case "query", "questionUrl":
			var text string
			_ = json.Unmarshal(raw, &text)
			query.Set(strings.ToUpper(key[:1])+key[1:], text)
		case "limit":
			name := "Limit"
			if in.Command == "search" {
				name = "Count"
			}
			query.Set(name, string(raw))
		case "offset":
			query.Set("Offset", string(raw))
		case "favlistUrlToken":
			query.Set("FavlistUrlToken", string(raw))
		default:
			return nil, cc.ErrInvalidInvocation
		}
	}
	Quota, err := z.Quota(ctx, v.Secret)
	var page zhihuPage
	if err == nil {
		available := false
		for _, item := range Quota {
			if item.APIID == api.group && item.RemainingQuota > 0 {
				available = true
			}
		}
		if !available {
			return nil, cc.ErrQuota
		}
		path := api.path
		if len(query) > 0 {
			path += "?" + query.Encode()
		}
		z.Mu.Lock()
		current, loadErr := z.File.Load()
		z.Mu.Unlock()
		if loadErr != nil || current.Revision != v.Revision {
			return nil, cc.ErrConnect
		}
		err = z.get(ctx, path, v.Secret, &page)
		if errors.Is(err, cc.ErrInvalidInvocation) {
			// Never echo provider messages or the query string into a tool error.
			hint := "请核对命令参数和查询目标"
			if args["limit"] != nil {
				hint = "请省略 limit 用默认数量重试，分页时使用返回的 nextOffset"
			}
			err = fmt.Errorf("%w: 知乎 %s 接口拒绝了请求（10001），%s", cc.ErrInvalidInvocation, in.Command, hint)
		}
	}
	if err != nil {
		return nil, err
	}
	return page.project(in.Command)
}
