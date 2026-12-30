// Package services implements the built-in service protocols and response projections.
package services

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type Client struct {
	*auth.Account
	ID     string
	HTTP   *http.Client
	Screen func(context.Context, string, map[string]string) error
	Music  MusicRunner
	cache  map[[32]byte]parcelResult
}

type Command struct {
	Command, Method string
	Arguments       json.RawMessage
}

// Screen the public endpoint before adding private fields. Never propagate
// net/http errors: they include the URL, which can contain a provider key.
func (p *Client) request(ctx context.Context, method, endpoint string, query url.Values, body any, bearer string) ([]byte, error) {
	headers := map[string]string{"Content-Type": "application/json"}
	if p.HTTP.Transport == nil || p.Screen != nil && p.Screen(ctx, endpoint, headers) != nil {
		return nil, cc.ErrProviderUnreachable
	}
	var data io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return nil, cc.ErrInvalidInvocation
		}
		data = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, data)
	if err != nil {
		return nil, cc.ErrProviderUnreachable
	}
	req.URL.RawQuery = query.Encode()
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	req.Close = true
	res, err := p.HTTP.Do(req)
	if err != nil {
		return nil, cc.ErrProviderUnreachable
	}
	defer res.Body.Close()
	switch res.StatusCode {
	case 401, 403:
		return nil, cc.ErrCredentialRejected
	case 429:
		return nil, cc.ErrRateLimit
	case 402:
		if p.ID == "kuaidi100" {
			return nil, cc.ErrParcelBalance
		}
	}
	if res.StatusCode != 200 {
		return nil, cc.ErrProviderUnreachable
	}
	raw, err := io.ReadAll(io.LimitReader(res.Body, guard.BodyLimit+1))
	if err != nil || len(raw) > guard.BodyLimit || len(raw) == 0 || !utf8.Valid(raw) {
		return nil, cc.ErrProviderUnreachable
	}
	return raw, nil
}

func protectedObject(raw []byte, secret string) (map[string]any, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var obj map[string]any
	if !json.Valid(raw) || d.Decode(&obj) != nil || obj == nil {
		return nil, cc.ErrProviderUnreachable
	}
	if echo, e := guard.ContainsSecret(raw, secret); echo || e != nil {
		return nil, cc.ErrResponseWithheld
	}
	return obj, nil
}

func copyValues(out, obj map[string]any, keys string) {
	for _, k := range strings.Fields(keys) {
		switch val := obj[k].(type) {
		case string:
			r := []rune(val)
			out[k] = string(r[:min(600, len(r))])
		case json.Number, bool, int:
			out[k] = val
		}
	}
}
func number(obj map[string]any, k string) int {
	n, _ := obj[k].(json.Number)
	v, _ := strconv.Atoi(n.String())
	return v
}
