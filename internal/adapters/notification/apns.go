package notification

import (
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"

	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"os"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

type APNSConfig struct {
	TeamID      string
	KeyID       string
	KeyFile     string
	Topic       string
	Environment string
}

func (c APNSConfig) Requested() bool {
	return c.TeamID != "" || c.KeyID != "" || c.KeyFile != "" || c.Topic != "" || c.Environment != ""
}

var (
	appleID = regexp.MustCompile(`^[A-Z0-9]{10}$`)
	topicID = regexp.MustCompile(`^[A-Za-z0-9-]+(?:[.][A-Za-z0-9-]+)+$`)
)

type APNS struct {
	config   APNSConfig
	key      *ecdsa.PrivateKey
	endpoint string
	client   *http.Client

	mu       sync.Mutex
	token    string
	issuedAt time.Time
}

func NewAPNS(c APNSConfig) (*APNS, error) {
	endpoint := "https://api.push.apple.com"
	switch c.Environment {
	case "", "production":
	case "sandbox":
		endpoint = "https://api.sandbox.push.apple.com"
	default:
		return nil, errors.New("invalid APNs environment")
	}
	if !appleID.MatchString(c.TeamID) || !appleID.MatchString(c.KeyID) || !topicID.MatchString(c.Topic) || c.KeyFile == "" {
		return nil, errors.New("APNs team, key ID, private key file, and bundle ID are required")
	}
	keyBytes, err := os.ReadFile(c.KeyFile)
	if err != nil {
		return nil, errors.New("could not load the APNs private key")
	}
	block, _ := pem.Decode(keyBytes)
	clear(keyBytes)
	if block == nil || block.Type != "PRIVATE KEY" {
		return nil, errors.New("invalid APNs private key encoding")
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	clear(block.Bytes)
	key, ok := parsed.(*ecdsa.PrivateKey)
	if err != nil || !ok || key.Curve != elliptic.P256() {
		return nil, errors.New("APNs requires a P-256 private key")
	}

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.ForceAttemptHTTP2 = true
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	return &APNS{
		config: c, key: key, endpoint: endpoint, client: &http.Client{
			Transport: transport,
			CheckRedirect: func(*http.Request, []*http.Request) error {
				return http.ErrUseLastResponse
			},
		},
	}, nil
}

func (p *APNS) bearer(now time.Time) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.token != "" && !now.Before(p.issuedAt) && now.Sub(p.issuedAt) < 45*time.Minute {
		return p.token, nil
	}
	header, _ := json.Marshal(map[string]string{"alg": "ES256", "kid": p.config.KeyID})
	claims, _ := json.Marshal(struct {
		Issuer string `json:"iss"`
		Issued int64  `json:"iat"`
	}{p.config.TeamID, now.Unix()})
	base64url := base64.RawURLEncoding
	unsigned := base64url.EncodeToString(header) + "." + base64url.EncodeToString(claims)
	hash := sha256.Sum256([]byte(unsigned))
	r, s, err := ecdsa.Sign(rand.Reader, p.key, hash[:])
	if err != nil {
		return "", err
	}
	var signature [64]byte
	r.FillBytes(signature[:32])
	s.FillBytes(signature[32:])
	p.token = unsigned + "." + base64url.EncodeToString(signature[:])
	p.issuedAt = now
	return p.token, nil
}

func (p *APNS) Send(ctx context.Context, payload notificationsdata.Request) notificationsdata.Outcome {
	now := time.Now()
	if len(payload.Token) == 0 || len(payload.Token) > notificationsdata.MaxTokenBytes {
		return notificationsdata.Outcome{Kind: notificationsdata.Rejected}
	}
	bodyBytes := payload.APNSPayload()
	if len(bodyBytes) == 0 {
		return notificationsdata.Outcome{Kind: notificationsdata.Rejected}
	}
	bearer, err := p.bearer(now)
	if err != nil {
		return notificationsdata.Outcome{Kind: notificationsdata.Retry}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost,
		p.endpoint+"/3/device/"+hex.EncodeToString(payload.Token), bytes.NewReader(bodyBytes))
	if err != nil {
		return notificationsdata.Outcome{Kind: notificationsdata.Rejected}
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "bearer "+bearer)
	topic, kind, priority, expiration := p.config.Topic, "alert", "5", payload.ExpiresAt.Unix()
	switch payload.Push {
	case notificationsdata.VoIPPush:
		if !payload.ExpiresAt.After(now) {
			return notificationsdata.Outcome{Kind: notificationsdata.Suppressed}
		}
		topic, kind, priority, expiration = topic+".voip", "voip", "10", 0
	case notificationsdata.AlarmPush:
		kind, expiration = "background", 0
		req.Header.Set("apns-collapse-id", "alarm-sync")
	case notificationsdata.AlertPush:
		req.Header.Set("apns-collapse-id", payload.ID)
	default:
		return notificationsdata.Outcome{Kind: notificationsdata.Rejected}
	}
	req.Header.Set("apns-topic", topic)
	req.Header.Set("apns-push-type", kind)
	req.Header.Set("apns-priority", priority)
	req.Header.Set("apns-id", payload.ID)
	req.Header.Set("apns-expiration", strconv.FormatInt(expiration, 10))
	response, err := p.client.Do(req)
	if err != nil {
		// HTTP client errors may contain the destination token in the URL.
		return notificationsdata.Outcome{Kind: notificationsdata.Retry}
	}
	defer response.Body.Close()
	if response.ProtoMajor != 2 {
		return notificationsdata.Outcome{Kind: notificationsdata.Rejected}
	}
	if response.StatusCode == http.StatusOK {
		return notificationsdata.Outcome{Kind: notificationsdata.Accepted}
	}
	var body struct {
		Reason    string `json:"reason"`
		Timestamp int64  `json:"timestamp"`
	}
	_ = json.NewDecoder(io.LimitReader(response.Body, 8<<10)).Decode(&body)
	switch {
	case response.StatusCode == http.StatusGone && (body.Reason == "Unregistered" || body.Reason == "ExpiredToken"):
		outcome := notificationsdata.Outcome{Kind: notificationsdata.InvalidToken}
		if body.Timestamp > 0 {
			outcome.InvalidatedAt = time.UnixMilli(body.Timestamp)
		}
		return outcome
	case response.StatusCode == http.StatusBadRequest && body.Reason == "BadDeviceToken":
		return notificationsdata.Outcome{Kind: notificationsdata.InvalidToken}
	case response.StatusCode >= 500:
		return notificationsdata.Outcome{Kind: notificationsdata.Retry, RetryAt: retryAfter(response.Header.Get("Retry-After"), now, 15*time.Minute)}
	case response.StatusCode == http.StatusTooManyRequests:
		return notificationsdata.Outcome{Kind: notificationsdata.Retry, RetryAt: retryAfter(response.Header.Get("Retry-After"), now, time.Minute)}
	default:
		return notificationsdata.Outcome{Kind: notificationsdata.Rejected}
	}
}

func retryAfter(value string, now time.Time, fallback time.Duration) time.Time {
	value = strings.TrimSpace(value)
	if seconds, err := strconv.Atoi(value); err == nil && seconds >= 1 && seconds <= 24*3600 {
		return now.Add(time.Duration(seconds) * time.Second)
	}
	if at, err := http.ParseTime(value); err == nil && at.After(now) {
		return at
	}
	return now.Add(fallback)
}
