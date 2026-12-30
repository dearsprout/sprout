package notification

import (
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"

	"context"
	"crypto/ecdh"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strings"
	"time"

	webpush "github.com/SherClockHolmes/webpush-go"
	outbound "github.com/dearsprout/sprout/internal/shared/network"
)

type WebPushConfig struct {
	PrivateKey string
	Subject    string
}

type WebPush struct {
	cfg       WebPushConfig
	publicKey string
	client    *http.Client
}

func NewWebPush(cfg WebPushConfig, network outbound.Route) (*WebPush, error) {
	if cfg.PrivateKey == "" && cfg.Subject == "" {
		return nil, nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(cfg.PrivateKey)
	if err != nil {
		return nil, errors.New("invalid Web Push private key")
	}
	key, err := ecdh.P256().NewPrivateKey(decoded)
	if err != nil {
		return nil, errors.New("invalid Web Push private key")
	}
	subject, err := url.Parse(cfg.Subject)
	if err != nil || subject.User != nil || (subject.Scheme != "https" || subject.Hostname() == "") &&
		(subject.Scheme != "mailto" || !strings.Contains(subject.Opaque, "@")) {
		return nil, errors.New("Web Push requires an HTTPS or mailto VAPID contact")
	}
	route := network
	if route == nil {
		return nil, outbound.ErrBlocked
	}
	return &WebPush{cfg: cfg, publicKey: base64.RawURLEncoding.EncodeToString(key.PublicKey().Bytes()), client: &http.Client{
		Transport:     &http.Transport{DialContext: route.DialContext, TLSHandshakeTimeout: 5 * time.Second, DisableKeepAlives: true},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (p *WebPush) PublicKey() string {
	if p == nil {
		return ""
	}
	return p.publicKey
}

func (p *WebPush) Send(ctx context.Context, request notificationsdata.Request) notificationsdata.Outcome {
	var s notificationsdata.WebSubscription
	if json.Unmarshal(request.Token, &s) != nil || s.Validate() != nil || !s.Enabled {
		return notificationsdata.Outcome{Kind: notificationsdata.Rejected}
	}
	ttl := int(time.Until(request.ExpiresAt).Seconds())
	if ttl <= 0 {
		return notificationsdata.Outcome{Kind: notificationsdata.Suppressed}
	}
	subject := strings.TrimPrefix(p.cfg.Subject, "mailto:")
	response, err := webpush.SendNotificationWithContext(ctx, request.WebPushPayload(), &s.Subscription, &webpush.Options{
		HTTPClient: p.client, Subscriber: subject, TTL: ttl, Topic: request.ID, RecordSize: 4096,
		VAPIDPublicKey: p.publicKey, VAPIDPrivateKey: p.cfg.PrivateKey,
	})
	if errors.Is(err, webpush.ErrMaxPadExceeded) {
		return notificationsdata.Outcome{Kind: notificationsdata.Rejected}
	}
	if err != nil {
		return notificationsdata.Outcome{Kind: notificationsdata.Retry}
	}
	defer response.Body.Close()
	switch {
	case response.StatusCode >= 200 && response.StatusCode < 300:
		return notificationsdata.Outcome{Kind: notificationsdata.Accepted}
	case response.StatusCode == http.StatusNotFound || response.StatusCode == http.StatusGone:
		return notificationsdata.Outcome{Kind: notificationsdata.InvalidToken}
	case response.StatusCode == http.StatusTooManyRequests || response.StatusCode >= 500:
		return notificationsdata.Outcome{Kind: notificationsdata.Retry, RetryAt: retryAfter(response.Header.Get("Retry-After"), time.Now(), time.Minute)}
	default:
		return notificationsdata.Outcome{Kind: notificationsdata.Rejected}
	}
}
