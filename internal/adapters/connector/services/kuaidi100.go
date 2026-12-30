package services

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type parcelResult struct {
	at  time.Time
	raw json.RawMessage
}

var parcelEndpoints = map[string]string{"query_trace": "queryTrace", "auto_number": "autoNumber", "estimate_time": "estimateTime", "estimate_time_with_logistic": "estimateTimeWithLogistic", "estimate_price": "estimatePrice"}

func (p *Client) Parcel(ctx context.Context, in Command, v auth.Credential) (json.RawMessage, error) {
	endpoint := parcelEndpoints[in.Command]
	if endpoint == "" {
		return nil, cc.ErrInvalidInvocation
	}
	q := url.Values{"responseFormat": {"json"}}
	var args map[string]json.RawMessage
	if json.Unmarshal(in.Arguments, &args) != nil {
		return nil, cc.ErrInvalidInvocation
	}
	for k, raw := range args {
		var value string
		if json.Unmarshal(raw, &value) != nil {
			value = string(raw)
		}
		q.Set(k, value)
	}
	if strings.HasPrefix(strings.ToUpper(q.Get("kuaidiNum")), "SF") && in.Command == "query_trace" && q.Get("phone") == "" {
		return nil, cc.ErrParcelPhone
	}
	key := sha256.Sum256([]byte(v.Revision + "\x00" + endpoint + "\x00" + q.Encode()))
	for id, entry := range p.cache {
		if time.Since(entry.at) > 3*time.Minute {
			delete(p.cache, id)
		}
	}
	if entry, ok := p.cache[key]; ok {
		return entry.raw, nil
	}
	q.Set("key", v.Secret)
	raw, err := p.request(ctx, "GET", "https://api.kuaidi100.com/stdio/"+endpoint, q, nil, "")
	if err != nil {
		return nil, err
	}
	obj, e := protectedObject(raw, v.Secret)
	if e != nil {
		return nil, e
	}
	if msg, _ := obj["message"].(string); msg != "" && msg != "ok" && msg != "成功" {
		switch {
		case strings.Contains(msg, "余额") || strings.Contains(msg, "充值") || strings.Contains(msg, "额度") || strings.Contains(msg, "欠费"):
			return nil, cc.ErrParcelBalance
		case strings.Contains(msg, "手机") || strings.Contains(msg, "电话"):
			return nil, cc.ErrParcelPhone
		case strings.Contains(strings.ToLower(msg), "key") || strings.Contains(msg, "授权"):
			return nil, cc.ErrCredentialRejected
		default:
			return nil, fmt.Errorf("%w: 快递100 未返回结果，请核对单号、公司或收寄地区，不要自动重试", cc.ErrInvalidInvocation)
		}
	}
	out := map[string]any{}
	copyValues(out, obj, "kuaidiCom kuaidicom kuaidiName kuaidiNum state fromTo fromName toName orderTime arrivalTime remainTime deliveryExpendTime expType from to weight")
	for _, k := range []string{"data", "combos"} {
		rows, ok := obj[k].([]any)
		if !ok {
			continue
		}
		items := []any{}
		for _, v := range rows[:min(60, len(rows))] {
			row := map[string]any{}
			m, _ := v.(map[string]any)
			copyValues(row, m, "time status context comCode name price expType productName")
			items = append(items, row)
		}
		out[k] = items
	}
	if len(out) == 0 {
		return nil, cc.ErrProviderUnreachable
	}
	out["queriedAt"] = time.Now().UTC()
	projected, e := json.Marshal(out)
	if e != nil {
		return nil, cc.ErrResponseWithheld
	}
	if p.cache == nil || len(p.cache) >= 128 {
		p.cache = map[[32]byte]parcelResult{}
	}
	p.cache[key] = parcelResult{time.Now(), projected}
	return projected, nil
}
