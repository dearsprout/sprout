package settings_test

import (
	"bytes"
	"context"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestSettingsAPIWebPush(t *testing.T) {
	store, ctx := sqltest.Database(t)
	const path = "/api/v1/web/notifications"
	const id = "browser-a"
	const sub = path + "/subscriptions/" + id
	unconfigured := server.New(store, server.Config{})
	got := sqltest.SettingsRequest(t, unconfigured, "GET", path, "", 200)
	if !strings.Contains(got, `"available":false`) {
		t.Fatal(got)
	}
	handler := server.New(store, server.Config{WebPushPublicKey: "fixture-public-key"})
	key, err := ecdh.P256().GenerateKey(rand.Reader)
	sqltest.Require(t, err)
	encode := base64.RawURLEncoding.EncodeToString
	endpoint := "https://push.example.org/subscriber"
	makeSubscription := func(endpoint string, enabled bool) string {
		body, err := json.Marshal(map[string]any{"endpoint": endpoint, "enabled": enabled, "keys": map[string]string{
			"p256dh": encode(key.PublicKey().Bytes()), "auth": encode(bytes.Repeat([]byte{1}, 16)),
		}})
		sqltest.Require(t, err)
		return string(body)
	}
	sqltest.SettingsRequest(t, handler, "PUT", sub, makeSubscription("https://localhost/internal", true), 400)
	sqltest.SettingsRequest(t, handler, "PUT", sub, makeSubscription(endpoint, true), 204)
	sqltest.SettingsRequest(t, handler, "PUT", path+"/subscriptions/other", makeSubscription(endpoint, true), 409)
	got = sqltest.SettingsRequest(t, handler, "GET", path+"?subscriptionId="+id, "", 200)
	if !strings.Contains(got, `"enabled":true`) || strings.Contains(got, endpoint) {
		t.Fatal(got)
	}
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Title: "private session"})
	sqltest.Require(t, err)
	appendReply := func() string {
		t.Helper()
		const private = "confidential reply"
		_, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "hello"})
		sqltest.Require(t, err)
		work, err := store.Claim(ctx, "settings-test", time.Minute)
		sqltest.Require(t, err)
		sqltest.Require(t, store.Finish(ctx, work, private, ""))
		messages, err := store.Messages(ctx, session.ID, 10)
		sqltest.Require(t, err)
		return messages[len(messages)-1].ID
	}
	message := appendReply()
	outbox := sqlite.WebPushOutbox{Store: store}
	now := time.Now().Add(time.Second)
	row, found, err := outbox.ClaimNotification(ctx, now)
	sqltest.Require(t, err)
	if !found {
		t.Fatal("missing notification for committed reply")
	}
	prepared, ready, err := outbox.PrepareNotification(ctx, row, now)
	sqltest.Require(t, err)
	if !ready || !bytes.Contains(prepared.Token, []byte(endpoint)) {
		t.Fatal("subscription missing from delivery")
	}
	got = sqltest.SettingsRequest(t, handler, "GET", sub+"/"+row.ID, "", 200)
	if !strings.Contains(got, message) || strings.Contains(got, endpoint) {
		t.Fatal(got)
	}
	sqltest.SettingsRequest(t, handler, "GET", path+"/subscriptions/other/"+row.ID, "", 404)
	sqltest.SettingsRequest(t, handler, "PUT", sub, makeSubscription(endpoint+"-rotated", true), 204)
	sqltest.Require(t, outbox.CompleteNotification(ctx, row, prepared.Revision, notificationsdata.Outcome{Kind: notificationsdata.InvalidToken}, now))
	enabled, err := store.WebPushEnabled(ctx, id)
	sqltest.Require(t, err)
	if !enabled {
		t.Fatal("stale 410 removed the replacement subscription")
	}
	now = now.Add(6 * time.Second)
	row, found, err = outbox.ClaimNotification(ctx, now)
	sqltest.Require(t, err)
	if !found {
		t.Fatal("rotated subscription was not retried")
	}
	prepared, ready, err = outbox.PrepareNotification(ctx, row, now)
	sqltest.Require(t, err)
	if !ready {
		t.Fatal("retry did not resolve the new subscription")
	}
	sqltest.Require(t, outbox.CompleteNotification(ctx, row, prepared.Revision, notificationsdata.Outcome{Kind: notificationsdata.InvalidToken}, now))
	var count int
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, `SELECT count(*) FROM web_push_subscriptions WHERE subscription_id=?`, id).Scan(&count))
	if count != 0 {
		t.Fatal("410 did not remove invalid subscription")
	}
	sqltest.SettingsRequest(t, handler, "DELETE", sub, "", 204)
	sqltest.SettingsRequest(t, handler, "DELETE", sub, "", 204)
}

func TestSettingsAPIConnectorIcon(t *testing.T) {
	store, _ := sqltest.Database(t)
	fixture := func(id string) connector.Registration {
		return connector.Registration{
			Definition: connectorcontract.Definition{ID: id, Name: id, ManagementKind: connectorcontract.Auth},
			Status:     func(context.Context) (connector.Status, error) { return connector.Status{}, nil },
		}
	}
	catalog, err := connector.New(fixture("mail"), fixture("weread"), fixture("gmail"), fixture("example"))
	sqltest.Require(t, err)
	handler := server.New(store, server.Config{Connectors: catalog})
	got := sqltest.SettingsRequest(t, handler, "GET", "/api/v1/connectors", "", 200)
	var entries []connectorcontract.Entry
	sqltest.Require(t, json.Unmarshal([]byte(got), &entries))
	if len(entries) != 4 {
		t.Fatal(got)
	}
	for _, entry := range entries {
		base := "/api/v1/connectors/" + entry.ID
		var detail connectorcontract.Entry
		sqltest.Require(t, json.Unmarshal([]byte(sqltest.SettingsRequest(t, handler, "GET", base, "", 200)), &detail))
		if detail.Icon != entry.Icon {
			t.Fatalf("%s: list and detail icons differ", entry.ID)
		}
		for _, variant := range []struct{ url, query string }{
			{entry.Icon.URL, "?v="}, {entry.Icon.DarkURL, "?appearance=dark&v="},
		} {
			body := sqltest.SettingsRequest(t, handler, "GET", variant.url, "", 200)
			sum := sha256.Sum256([]byte(body))
			prefix := base + "/icon" + variant.query
			if want := prefix + fmt.Sprintf("%x", sum[:6]); variant.url != want {
				t.Fatalf("got %s, want %s", variant.url, want)
			}
			if stale := sqltest.SettingsRequest(t, handler, "GET", prefix+"old", "", 200); stale != body {
				t.Fatalf("%s: v changed the response", variant.url)
			}
			switch entry.ID {
			case "mail", "weread":
				if !strings.HasPrefix(body, "\x89PNG\r\n\x1a\n") {
					t.Fatalf("%s: missing app PNG", entry.ID)
				}
			case "gmail":
				if !strings.Contains(body, `width="96" height="96"`) || !strings.Contains(body, "<path") {
					t.Fatal("missing brand SVG")
				}
			case "example":
				if !strings.Contains(body, ">E</text>") {
					t.Fatal("missing initial SVG")
				}
			}
		}
	}
	sqltest.SettingsRequest(t, handler, "GET", "/api/v1/connectors/missing/icon", "", 404)
	got = sqltest.SettingsRequest(t, handler, "GET", "/api/v1/browser/cookies", "", 200)
	if !strings.Contains(got, `"clearable":false`) {
		t.Fatal(got)
	}
	sqltest.SettingsRequest(t, handler, "DELETE", "/api/v1/browser/cookies", "", 503)
}

func TestSettingsAPISchemaOnExistingDatabase(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Title: "existing data"})
	sqltest.Require(t, err)
	sqltest.Require(t, store.Migrate(ctx))
	sqltest.Require(t, store.Migrate(ctx))
	var preserved string
	sqltest.Require(t, store.Pool.QueryRowContext(ctx, "SELECT session_id FROM sessions WHERE session_id=?", session.ID).Scan(&preserved))
	if preserved != session.ID {
		t.Fatal("existing session was not preserved")
	}
	_, err = store.WebPushEnabled(ctx, "missing")
	sqltest.Require(t, err)
}
