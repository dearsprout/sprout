package sqlitetest

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func VerifySessionEventReplay(t *testing.T, handler http.Handler, after int64, id string, kind chatdata.SessionKind, operation string) {
	t.Helper()
	s := httptest.NewServer(handler)
	defer s.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, "GET", s.URL+"/api/v1/sessions/events", nil)
	Require(t, err)
	r.Header.Set("Last-Event-ID", fmt.Sprint(after))
	response, err := s.Client().Do(r)
	Require(t, err)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("inventory stream returned %d", response.StatusCode)
	}
	scan := bufio.NewScanner(response.Body)
	var event string
	for scan.Scan() {
		line := scan.Text()
		if name, ok := strings.CutPrefix(line, "event: "); ok {
			event = name
		}
		if jsonText, ok := strings.CutPrefix(line, "data: "); ok {
			var change chatdata.SessionEvent
			Require(t, json.Unmarshal([]byte(jsonText), &change))
			if event == "session.changed" && change.SessionID == id && change.Kind == kind && change.Operation == operation && change.Revision > after {
				return
			}
		}
	}
	t.Fatalf("%s event was not replayed: %v", operation, scan.Err())
}

func TaskMovePrimary(t *testing.T, s *sqlite.Store) chatdata.Session {
	t.Helper()
	ctx := t.Context()
	primary, err := s.PrimarySession(ctx)
	if err == nil {
		return primary
	}
	if !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal(err)
	}
	primary, err = s.CreateSession(ctx, chatdata.SessionInput{Title: "Task transfer destination", Kind: chatdata.SessionChat})
	Require(t, err)
	_, err = s.Pool.ExecContext(ctx, "UPDATE session_settings SET is_primary=true WHERE session_id=?1", primary.ID)
	Require(t, err)
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := s.Pool.ExecContext(ctx, "UPDATE session_settings SET is_primary=false WHERE session_id=?1", primary.ID)
		Require(t, err)
	})
	return primary
}

func ReadMessageReplySSE(t *testing.T, ctx context.Context, handler http.Handler, sessionID string, message chatdata.Message) {
	t.Helper()
	api := httptest.NewServer(handler)
	defer api.Close()
	streamCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	request, err := http.NewRequestWithContext(streamCtx, http.MethodGet,
		api.URL+"/api/v1/sessions/"+sessionID+"/events", nil)
	Require(t, err)
	request.Header.Set("Last-Event-ID", strconv.FormatInt(message.Seq-1, 10))
	response, err := api.Client().Do(request)
	Require(t, err)
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK || !strings.HasPrefix(response.Header.Get("Content-Type"), "text/event-stream") {
		t.Fatalf("expected event stream, got HTTP %d with content type %q", response.StatusCode, response.Header.Get("Content-Type"))
	}
	scanner := bufio.NewScanner(response.Body)
	for scanner.Scan() {
		raw, ok := strings.CutPrefix(scanner.Text(), "data: ")
		if !ok {
			continue
		}
		var event chatdata.Event
		Require(t, json.Unmarshal([]byte(raw), &event))
		var data chatdata.Message
		Require(t, json.Unmarshal(event.Data, &data))
		want, err := json.Marshal(message)
		Require(t, err)
		got, err := json.Marshal(data)
		Require(t, err)
		if event.Seq != message.Seq || event.Type != "message.created" || string(got) != string(want) {
			t.Fatalf("SSE replay disagrees with cold message history: %+v, %+v", event, data)
		}
		return
	}
	t.Fatalf("SSE reply was absent: %v", scanner.Err())
}

// EventMessage decodes the message on creation and update frames.
func EventMessage(t *testing.T, e chatdata.Event) chatdata.Message {
	t.Helper()
	var m chatdata.Message
	if e.Type == "message.created" || e.Type == "message.updated" {
		Require(t, json.Unmarshal(e.Data, &m))
	}
	return m
}
