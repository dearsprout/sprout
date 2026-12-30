package widgets_test

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/widgets"
	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestWidgetCAS(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sid := sqltest.TaskMovePrimary(t, s).ID
	_, err := s.Submit(ctx, workdata.Submission{SessionID: sid, Text: "保留这条消息"})
	sqltest.Require(t, err)
	w, err := s.Claim(ctx, "test", time.Minute)
	sqltest.Require(t, err)
	id := record.NewID()
	service := widgets.Service{Store: s}
	sqltest.Require(t, service.Create(ctx, w, id, "<p>测试</p>", "", "", false))
	sqltest.Require(t, s.Migrate(ctx))
	m, err := s.Messages(ctx, sid, 10)
	sqltest.Require(t, err)
	if len(m) != 1 || m[0].Text != "保留这条消息" {
		t.Fatal(m)
	}
	other, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	if _, err := s.Widget(ctx, other.ID, id); !errors.Is(err, record.ErrNotFound) {
		t.Fatal(err)
	}
	if _, err := s.UpdateWidgetState(ctx, other.ID, id, data.State{Value: json.RawMessage("{}")}); !errors.Is(err, record.ErrNotFound) {
		t.Fatal(err)
	}
	results := make(chan error, 2)
	for _, v := range []string{`{"count":1}`, `{"count":2}`} {
		go func() {
			_, err := s.UpdateWidgetState(ctx, sid, id, data.State{Value: json.RawMessage(v)})
			results <- err
		}()
	}
	a, b := <-results, <-results
	if (a == nil) == (b == nil) || !errors.Is(errors.Join(a, b), record.ErrConflict) {
		t.Fatal(a, b)
	}
	got, err := s.Widget(ctx, sid, id)
	sqltest.Require(t, err)
	if got.Version != 1 || got.CreatedAt.IsZero() || got.UpdatedAt.Before(got.CreatedAt) || !strings.Contains(string(got.Value), "count") {
		t.Fatal(got)
	}
	sqltest.ExpireDelegationLease(t, s, ctx, w.ID)
	if service.Present(ctx, w, id) == nil || service.Create(ctx, w, record.NewID(), "x", "", "", true) == nil {
		t.Fatal("expired lease published a widget")
	}
}
