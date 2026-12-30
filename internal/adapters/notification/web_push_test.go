package notification

import (
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"

	"bytes"
	"crypto/ecdh"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	outbound "github.com/dearsprout/sprout/internal/adapters/network"
)

type webPushTransport func(*http.Request) (*http.Response, error)

func (f webPushTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestWebPushEncryptsAndClassifiesProviderResponse(t *testing.T) {
	curve := ecdh.P256()
	signing, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	subscriber, err := curve.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	route, err := outbound.New(outbound.Config{})
	if err != nil {
		t.Fatal(err)
	}
	p, err := NewWebPush(WebPushConfig{PrivateKey: encode(signing.Bytes()), Subject: "mailto:push@example.org"}, route)
	if err != nil {
		t.Fatal(err)
	}
	if p.PublicKey() != encode(signing.PublicKey().Bytes()) {
		t.Fatal("incorrect VAPID public key")
	}
	sub := notificationsdata.WebSubscription{Enabled: true}
	sub.Endpoint = "https://push.example.org/endpoint"
	sub.Keys.P256dh = encode(subscriber.PublicKey().Bytes())
	sub.Keys.Auth = encode(bytes.Repeat([]byte{2}, 16))
	data, err := json.Marshal(sub)
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		status int
		want   notificationsdata.OutcomeKind
	}{
		{201, notificationsdata.Accepted}, {404, notificationsdata.InvalidToken}, {410, notificationsdata.InvalidToken}, {429, notificationsdata.Retry}, {503, notificationsdata.Retry}, {307, notificationsdata.Rejected},
	} {
		p.client.Transport = webPushTransport(func(r *http.Request) (*http.Response, error) {
			ciphertext, err := io.ReadAll(r.Body)
			if err != nil {
				t.Fatal(err)
			}
			if r.Method != "POST" || r.URL.String() != sub.Endpoint || r.Header.Get("Content-Encoding") != "aes128gcm" ||
				!strings.HasPrefix(r.Header.Get("Authorization"), "vapid t=") || !strings.Contains(r.Header.Get("Authorization"), p.PublicKey()) ||
				len(ciphertext) < 103 || len(ciphertext) > 4096 || bytes.Contains(ciphertext, []byte("notificationId")) ||
				bytes.Contains(ciphertext, []byte("消息预览")) || r.Header.Get("Topic") != "e8b706674afe452fa049f4253f8dc4cd" {
				t.Fatal("invalid Web Push request")
			}
			return &http.Response{StatusCode: test.status, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(""))}, nil
		})
		got := p.Send(t.Context(), notificationsdata.Request{ID: "e8b706674afe452fa049f4253f8dc4cd", Token: data, ExpiresAt: time.Now().Add(time.Minute),
			Alert: notificationsdata.Alert{Title: strings.Repeat("&", 120) + "…", Body: strings.Repeat("消息预览🌱", 24) + "…"}})
		if got.Kind != test.want {
			t.Fatalf("status %d: %s, want %s", test.status, got.Kind, test.want)
		}
	}
	p.client.Transport = webPushTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("oversized payload reached the gateway")
		return nil, nil
	})
	tooLarge := notificationsdata.Request{Token: data, ExpiresAt: time.Now().Add(time.Minute),
		Alert: notificationsdata.Alert{Title: "Sprout", Body: strings.Repeat("🌱", 1024)}}
	if got := p.Send(t.Context(), tooLarge); got.Kind != notificationsdata.Rejected {
		t.Fatal("oversized payload must not be retried")
	}
}
