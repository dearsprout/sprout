package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"unicode"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

// ModelDirectory executes one explicit directory request without following redirects.
type ModelDirectory struct {
	endpoint string
	key      string
	client   *http.Client
}

func NewModelDirectory(endpoint, key string, transport func(*url.URL) *http.Transport) *ModelDirectory {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return nil
	}
	return &ModelDirectory{u.String(), key, &http.Client{Transport: transport(u), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
}

func (d *ModelDirectory) List(ctx context.Context) ([]string, error) {
	if d == nil {
		return nil, data.ErrListUnsupported
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, d.endpoint, nil)
	if err != nil {
		return nil, errors.New("模型目录地址无效")
	}
	req.Header.Set("Accept", "application/json")
	if d.key != "" {
		req.Header.Set("Authorization", "Bearer "+d.key)
	}
	res, err := d.client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("无法连接提供商模型目录")
	}
	if res.StatusCode < 200 || res.StatusCode >= 300 {
		if res.StatusCode == 401 || res.StatusCode == 403 {
			res.Body.Close()
			return nil, data.ErrInvalidKey
		}
		failure := httpFailure(res, d.key)
		switch res.StatusCode {
		case 404, 405, 501:
			return nil, data.ErrListUnsupported
		}
		if strings.Contains(failure.ResponseSummary, "not supported") {
			return nil, data.ErrListUnsupported
		}
		return nil, fmt.Errorf("HTTP %d · %s", res.StatusCode, failure.ResponseSummary)
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, maxResponse+1))
	var data struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err != nil || len(raw) > maxResponse || json.Unmarshal(raw, &data) != nil || data.Data == nil {
		return nil, errors.New("提供商模型目录格式无效")
	}
	ids := make([]string, 0, len(data.Data))
	seen := make(map[string]bool, len(data.Data))
	for _, m := range data.Data {
		if strings.TrimSpace(m.ID) == "" || strings.TrimSpace(m.ID) != m.ID || strings.ContainsFunc(m.ID, unicode.IsControl) || d.key != "" && strings.Contains(m.ID, d.key) {
			return nil, errors.New("提供商返回了无效模型 ID")
		}
		if !seen[m.ID] {
			seen[m.ID] = true
			ids = append(ids, m.ID)
		}
	}
	return ids, nil
}
