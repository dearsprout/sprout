package chat_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestEnsurePrimarySessionColdStartIsIdempotent(t *testing.T) {
	s, ctx := sqltest.Database(t)
	if _, err := s.PrimarySession(ctx); !errors.Is(err, recorderr.ErrNotFound) {
		t.Fatal("primary exists before initialization", err)
	}
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	if !primary.IsPrimary || primary.Kind != chatdata.SessionChat || primary.Archived || primary.Title != "主聊天" {
		t.Fatal("incorrect primary", primary)
	}
	for i := 0; i < 3; i++ {
		again, err := s.EnsurePrimarySession(ctx)
		sqltest.Require(t, err)
		if again.ID != primary.ID {
			t.Fatal("primary identity changed")
		}
	}
	events, err := s.SessionInventoryEvents(ctx, 0)
	sqltest.Require(t, err)
	if len(events) != 1 || events[0].SessionID != primary.ID || events[0].Operation != "created" {
		t.Fatal("initialization emitted duplicate or conversion events", events)
	}
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	if side.IsPrimary || side.Kind != chatdata.SessionSideChat {
		t.Fatal("side chat became primary")
	}
	_, err = s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionChat})
	if !errors.Is(err, recorderr.ErrConflict) {
		t.Fatal("second chat created", err)
	}
}

func TestEnsurePrimarySessionNeverSelectsOrReclassifiesExistingChats(t *testing.T) {
	s, ctx := sqltest.Database(t)
	var existing []chatdata.Session
	for i := 0; i < 2; i++ {
		session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionChat})
		sqltest.Require(t, err)
		existing = append(existing, session)
	}
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	existing = append(existing, side)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	for _, before := range existing {
		after, err := transaction.ScanSession(s.Pool.QueryRowContext(ctx, transaction.SessionByID, before.ID))
		sqltest.Require(t, err)
		if after.ID == primary.ID || after.Kind != before.Kind || after.IsPrimary {
			t.Fatal("initialization altered an existing conversation", before, after)
		}
	}
	events, err := s.SessionInventoryEvents(ctx, 0)
	sqltest.Require(t, err)
	for _, event := range events {
		if event.Operation != "created" {
			t.Fatal("initialization reclassified history", event)
		}
	}
}

func TestEnsurePrimarySessionConcurrentStoresCreateExactlyOnePrimary(t *testing.T) {
	s, ctx := sqltest.Database(t)
	var databasePath string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&databasePath))
	peer, err := sqlite.Open(ctx, databasePath, policies.New())
	sqltest.Require(t, err)
	defer peer.Close()
	const count = 12
	results := make(chan chatdata.Session, count)
	failures := make(chan error, count)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i := 0; i < count; i++ {
		wg.Add(1)
		store := s
		if i%2 == 1 {
			store = peer
		}
		go func() {
			defer wg.Done()
			<-start
			session, err := store.EnsurePrimarySession(ctx)
			if err != nil {
				failures <- err
			} else {
				results <- session
			}
		}()
	}
	close(start)
	wg.Wait()
	close(results)
	close(failures)
	for err := range failures {
		t.Error(err)
	}
	var id string
	for session := range results {
		if id == "" {
			id = session.ID
		}
		if session.ID != id || !session.IsPrimary {
			t.Fatal("concurrent ensure returned different primaries")
		}
	}
	var sessions, events int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM sessions`).Scan(&sessions))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_inventory_events`).Scan(&events))
	if sessions != 1 || events != 1 {
		t.Fatal("concurrent initialization duplicated state", sessions, events)
	}
}

func TestPrimarySessionHTTPCreatesThenReadsSameConversation(t *testing.T) {
	s, _ := sqltest.Database(t)
	api := server.New(s, server.Config{})
	var id string
	for _, method := range []string{http.MethodPut, http.MethodPut, http.MethodGet} {
		req := httptest.NewRequest(method, "http://localhost/api/v1/sessions/primary", nil).WithContext(context.Background())
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatal(w.Code, w.Body.String())
		}
		var got chatdata.Session
		sqltest.Require(t, json.Unmarshal(w.Body.Bytes(), &got))
		if id == "" {
			id = got.ID
		}
		if got.ID != id || !got.IsPrimary {
			t.Fatal("HTTP ensure changed primary", got)
		}
	}
}
