package notification

import (
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"

	"github.com/dearsprout/sprout/internal/features/notifications"

	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestAPNSLocalProtocol(t *testing.T) {
	privateKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	keyBytes, err := x509.MarshalPKCS8PrivateKey(privateKey)
	if err != nil {
		t.Fatal(err)
	}
	file := filepath.Join(t.TempDir(), "fixture.p8")
	if err := os.WriteFile(file, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyBytes}), 0600); err != nil {
		t.Fatal(err)
	}

	provider, err := NewAPNS(APNSConfig{TeamID: "TEAM000001", KeyID: "KEY0000001", KeyFile: file, Topic: "example.Sprout", Environment: "sandbox"})
	if err != nil {
		t.Fatal(err)
	}
	if provider.endpoint != "https://api.sandbox.push.apple.com" {
		t.Fatal("incorrect sandbox hostname")
	}
	const id = "6748b4bf-9769-4543-8925-da44199ace6d"
	const expectedTag = "b310723a3a278373c40603525623bbcb"
	installationID := "D6D60D66-9253-4748-B3D7-39E7F0BFEDB0"
	tag := notifications.InstallationTag(installationID)
	if tag != expectedTag || tag == notifications.InstallationTag("384f635c-305b-4a66-b142-7fdd6ab3dc93") {
		t.Fatal("installation tag did not match its versioned digest")
	}
	submitted := notificationsdata.Request{ID: id, InstallationTag: tag, Alert: notificationsdata.Alert{Title: "私密会话", Body: "私密正文"}, Token: []byte{1, 2, 3, 4, 160}, ExpiresAt: time.Now().Add(time.Minute)}
	if strings.Contains(string((notificationsdata.Request{ID: id}).APNSPayload()), "installationTag") {
		t.Fatal("a payload without an installation tag should omit the field")
	}
	var count atomic.Int32
	fixture := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ProtoMajor != 2 || r.Method != "POST" || r.URL.Path != "/3/device/01020304a0" ||
			r.Header.Get("apns-id") != id || r.Header.Get("apns-collapse-id") != id ||
			r.Header.Get("apns-push-type") != "alert" || r.Header.Get("apns-topic") != "example.Sprout" ||
			r.Header.Get("apns-expiration") == "" {
			t.Error("provider did not send the expected APNs request")
		}
		var payload map[string]json.RawMessage
		if err := json.NewDecoder(r.Body).Decode(&payload); err != nil || len(payload) != 4 ||
			string(payload["targetKind"]) != `"session"` || string(payload["notificationId"]) != `"`+id+`"` || string(payload["installationTag"]) != `"`+expectedTag+`"` ||
			string(payload["aps"]) != `{"alert":{"title":"私密会话","body":"私密正文"}}` {
			t.Error("incorrect APNs alert or routing fields")
		}
		parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "bearer "), ".")
		if len(parts) != 3 {
			t.Error("provider JWT missing")
		} else {
			signature, err := base64.RawURLEncoding.DecodeString(parts[2])
			claim, claimErr := base64.RawURLEncoding.DecodeString(parts[1])
			if err != nil || claimErr != nil || len(signature) != 64 || !strings.Contains(string(claim), "TEAM000001") {
				t.Error("invalid provider JWT payload")
			} else {
				digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
				if !ecdsa.Verify(&privateKey.PublicKey, digest[:], new(big.Int).SetBytes(signature[:32]), new(big.Int).SetBytes(signature[32:])) {
					t.Error("invalid provider JWT signature")
				}
			}
		}
		switch count.Add(1) {
		case 1:
			w.Header().Set("Retry-After", "2")
			w.WriteHeader(503)
		case 2:
			w.WriteHeader(200)
		default:
			w.WriteHeader(410)
			_, _ = w.Write([]byte(`{"reason":"Unregistered","timestamp":1787000000123}`))
		}
	}))
	fixture.EnableHTTP2 = true
	fixture.StartTLS()
	defer fixture.Close()
	provider.endpoint = fixture.URL
	provider.client = fixture.Client()

	ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
	defer cancel()
	oversized := submitted
	oversized.Alert.Body = strings.Repeat("&", 700)
	if outcome := provider.Send(ctx, oversized); outcome.Kind != notificationsdata.Rejected || count.Load() != 0 {
		t.Fatal("oversized alert must be rejected locally")
	}
	before := time.Now()
	if outcome := provider.Send(ctx, submitted); outcome.Kind != notificationsdata.Retry || outcome.RetryAt.Before(before.Add(2*time.Second)) {
		t.Fatalf("APNs 503=%+v", outcome)
	}
	if outcome := provider.Send(ctx, submitted); outcome.Kind != notificationsdata.Accepted {
		t.Fatalf("APNs acceptance=%+v", outcome)
	}
	if outcome := provider.Send(ctx, submitted); outcome.Kind != notificationsdata.InvalidToken || outcome.InvalidatedAt.UnixMilli() != 1787000000123 {
		t.Fatalf("APNs unregistration=%+v", outcome)
	}
	for _, tc := range []struct {
		push                       notificationsdata.PushKind
		kind, topic, priority, aps string
	}{
		{notificationsdata.VoIPPush, "voip", "example.Sprout.voip", "10", "{}"},
		{notificationsdata.AlarmPush, "background", "example.Sprout", "5", `{"content-available":1}`},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			local := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.ProtoMajor != 2 || r.Header.Get("apns-topic") != tc.topic || r.Header.Get("apns-push-type") != tc.kind || r.Header.Get("apns-priority") != tc.priority || r.Header.Get("apns-expiration") != "0" {
					t.Error("incorrect device push headers")
				}
				var body map[string]json.RawMessage
				if json.NewDecoder(r.Body).Decode(&body) != nil || string(body["aps"]) != tc.aps || string(body["installationTag"]) != `"`+tag+`"` {
					t.Error("invalid private push envelope")
				}
				if tc.push == notificationsdata.VoIPPush {
					var expires time.Time
					if len(body) != 4 || string(body["incomingId"]) != `"`+id+`"` || json.Unmarshal(body["expiresAt"], &expires) != nil || !expires.Equal(submitted.ExpiresAt) {
						t.Error("unexpected VoIP data")
					}
				} else if len(body) != 3 || string(body["alarmSync"]) != "true" {
					t.Error("unexpected background data")
				}
			}))
			local.EnableHTTP2 = true
			local.StartTLS()
			defer local.Close()
			provider.endpoint, provider.client = local.URL, local.Client()
			req := submitted
			req.Push = tc.push
			if out := provider.Send(ctx, req); out.Kind != notificationsdata.Accepted {
				t.Fatal(out)
			}
			if tc.push == notificationsdata.VoIPPush {
				req.ExpiresAt = time.Now().Add(-time.Second)
				if out := provider.Send(ctx, req); out.Kind != notificationsdata.Suppressed {
					t.Fatal(out)
				}
			}
		})
	}
}
