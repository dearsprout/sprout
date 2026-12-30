// Package remote handles connector gateway and Sentinel requests and sync receipts.
package remote

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

const packageResponseLimit = 2 << 20

type Gateway struct {
	base  *url.URL
	token string
	appID string
	HTTP  *http.Client

	mu        sync.Mutex
	directory map[string]ConnectorRow
	expires   time.Time
}

type ConnectorRow struct {
	ID          string `json:"id"`
	State       string `json:"state"`
	NeedsReauth bool   `json:"needs_reauth"`
}

type accountRow struct {
	ID          string `json:"account_id"`
	Name        string `json:"display_name"`
	IsDefault   bool   `json:"is_default"`
	Connected   *bool  `json:"connected"`
	NeedsReauth bool   `json:"needs_reauth"`
}

type scopeRow struct {
	Status         connectorcontract.AccessState `json:"status"`
	AccountID      string                        `json:"account_id"`
	RequiredScopes []string                      `json:"required_scopes"`
	GrantedScopes  *[]string                     `json:"granted_scopes"`
}

func New(origin, token, appID string) (*Gateway, error) {
	base, err := url.Parse(origin)
	if err != nil || base.Host == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		return nil, errors.New("invalid connector origin")
	}
	ip := net.ParseIP(base.Hostname())
	local := strings.EqualFold(base.Hostname(), "localhost") || ip != nil && ip.IsLoopback()
	if base.Scheme != "https" && !(base.Scheme == "http" && local) {
		return nil, errors.New("connector origin requires HTTPS or local HTTP")
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	client := &http.Client{Transport: transport, Timeout: 6 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	return &Gateway{base: base, token: token, appID: appID, HTTP: client}, nil
}

func (g *Gateway) Get(ctx context.Context, suffix string, query url.Values) (json.RawMessage, error) {
	return g.Request(ctx, http.MethodGet, suffix, query, "")
}

func (g *Gateway) Request(ctx context.Context, method, suffix string, query url.Values, requestBody string) (json.RawMessage, error) {
	response, err := g.send(ctx, method, "/api/connectors"+suffix, query, requestBody)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode == http.StatusNotFound {
		return nil, connectorcontract.ErrNotFound
	}
	if response.StatusCode == http.StatusConflict {
		return nil, connectorcontract.ErrApprovalRequired
	}
	if response.StatusCode != http.StatusOK {
		return nil, connectorcontract.ErrUnavailable
	}
	body, err := readJSON(response.Body)
	if err != nil {
		return nil, err
	}
	// Gateways can return a successful result directly or in an envelope.
	var envelope struct {
		OK     *bool           `json:"ok"`
		Result json.RawMessage `json:"result"`
	}
	if json.Unmarshal(body, &envelope) == nil && envelope.OK != nil {
		// A direct disconnect reply also has its own ok field.
		if method == http.MethodPost && strings.HasSuffix(suffix, "/disconnect") && envelope.Result == nil {
			return body, nil
		}
		if !*envelope.OK || len(envelope.Result) == 0 || string(envelope.Result) == "null" {
			return nil, connectorcontract.ErrUnavailable
		}
		return envelope.Result, nil
	}
	return body, nil
}

func (g *Gateway) send(ctx context.Context, method, path string, query url.Values, requestBody string) (*http.Response, error) {
	target := *g.base
	target.Path = strings.TrimRight(g.base.Path, "/") + path
	target.RawPath = ""
	target.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, method, target.String(), strings.NewReader(requestBody))
	if err != nil {
		return nil, connectorcontract.ErrUnavailable
	}
	req.Header.Set("Accept", "application/json")
	if requestBody != "" {
		req.Header.Set("Content-Type", "application/json")
	}
	if g.token != "" {
		req.Header.Set("Authorization", "Bearer "+g.token)
	}
	if g.appID != "" {
		req.Header.Set("X-App-Id", g.appID)
	}
	response, err := g.HTTP.Do(req)
	if err != nil {
		return nil, connectorcontract.ErrUnavailable
	}
	return response, nil
}

func readJSON(source io.Reader) (json.RawMessage, error) {
	body, err := io.ReadAll(io.LimitReader(source, packageResponseLimit+1))
	if err != nil || len(body) > packageResponseLimit || !json.Valid(body) {
		return nil, connectorcontract.ErrUnavailable
	}
	return body, nil
}

func rowsOf[T any](body json.RawMessage, key string) ([]T, error) {
	var list []T
	if json.Unmarshal(body, &list) == nil && list != nil {
		return list, nil
	}
	var envelope map[string]json.RawMessage
	if json.Unmarshal(body, &envelope) != nil || json.Unmarshal(envelope[key], &list) != nil || list == nil {
		return nil, connectorcontract.ErrUnavailable
	}
	return list, nil
}

func (g *Gateway) Lookup(ctx context.Context, id string) (ConnectorRow, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if time.Now().After(g.expires) {
		rows, err := g.ConnectorRows(ctx)
		if err != nil {
			return ConnectorRow{}, err
		}
		next := make(map[string]ConnectorRow, len(rows))
		for _, row := range rows {
			if manifest.ValidID.MatchString(row.ID) {
				next[row.ID] = row
			}
		}
		g.directory, g.expires = next, time.Now().Add(2*time.Second)
	}
	row, found := g.directory[id]
	if !found {
		return ConnectorRow{}, connectorcontract.ErrNotFound
	}
	return row, nil
}

func (g *Gateway) ConnectorRows(ctx context.Context) ([]ConnectorRow, error) {
	body, err := g.Get(ctx, "", nil)
	if err != nil {
		return nil, err
	}
	return rowsOf[ConnectorRow](body, "connectors")
}

func (g *Gateway) connectorRow(ctx context.Context, id string) (ConnectorRow, error) {
	rows, err := g.ConnectorRows(ctx)
	if err != nil {
		return ConnectorRow{}, err
	}
	var match ConnectorRow
	for _, row := range rows {
		if row.ID == id {
			if match.ID != "" {
				return ConnectorRow{}, connectorcontract.ErrUnavailable
			}
			match = row
		}
	}
	if match.ID == "" {
		return ConnectorRow{}, connectorcontract.ErrNotFound
	}
	return match, nil
}

func (g *Gateway) Accounts(ctx context.Context, id string) ([]connectorcontract.LinkedAccount, error) {
	body, err := g.Get(ctx, "/"+id+"/accounts", nil)
	if err != nil {
		return nil, err
	}
	rows, err := rowsOf[accountRow](body, "accounts")
	if err != nil {
		return nil, err
	}
	accounts := make([]connectorcontract.LinkedAccount, 0, len(rows))
	for _, row := range rows {
		if row.Connected != nil && !*row.Connected {
			continue
		}
		name := strings.TrimSpace(row.Name)
		if name == "" {
			name = row.ID
		}
		accounts = append(accounts, connectorcontract.LinkedAccount{Account: connectorcontract.Account{
			ID: row.ID, Name: name, IsDefault: row.IsDefault, NeedsReauth: row.NeedsReauth,
		}})
	}
	return accounts, nil
}

func (g *Gateway) Access(ctx context.Context, id string, method connectorcontract.Method, account string) (connectorcontract.Access, error) {
	query := url.Values{}
	if account != "" {
		query.Set("account_id", account)
	}
	body, err := g.Get(ctx, "/"+id+"/scopes/"+method.ID+"/status", query)
	if err != nil {
		return connectorcontract.Access{}, err
	}
	var scope scopeRow
	if json.Unmarshal(body, &scope) != nil || scope.Status != connectorcontract.Granted && scope.Status != connectorcontract.Missing && scope.Status != connectorcontract.Unknown {
		return connectorcontract.Access{}, connectorcontract.ErrUnavailable
	}
	if scope.AccountID != "" && (!manifest.ValidID.MatchString(scope.AccountID) || account != "" && scope.AccountID != account) {
		return connectorcontract.Access{}, connectorcontract.ErrUnavailable
	}
	if scope.RequiredScopes == nil {
		scope.RequiredScopes = append([]string{}, method.RequiredScopes...)
	}
	return connectorcontract.Access{Status: scope.Status, AccountID: scope.AccountID,
		RequiredScopes: scope.RequiredScopes, GrantedScopes: scope.GrantedScopes}, nil
}

func (g *Gateway) InvalidateDirectory() {
	g.mu.Lock()
	g.expires = time.Time{}
	g.mu.Unlock()
}
