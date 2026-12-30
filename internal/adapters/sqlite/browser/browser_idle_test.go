package browser_test

import (
	"context"
	"errors"
	"sync"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/bootstrap/tools"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	bc "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type watchedBrowser struct{ sqltest.BrowserFixture }

func (*watchedBrowser) StreamFrames(ctx context.Context, _ func(bc.LiveFrame)) error {
	<-ctx.Done()
	return ctx.Err()
}

func TestBrowserEvictionRespectsViewersControlAndConcurrentAdmission(t *testing.T) {
	store, ctx := sqltest.Database(t)
	files, _ := browserSnapshotFiles(t, store)
	lifetime, cancel := context.WithCancel(ctx)
	manager := browser.New(lifetime, store, browserLauncherFunc(func(context.Context) (bc.Engine, error) { return &watchedBrowser{}, nil }), browser.WithSnapshots(files))
	defer func() { cancel(); manager.Wait() }()
	session, err := store.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat})
	sqltest.Require(t, err)
	var runs []bc.Snapshot
	for i := range 4 {
		work, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "查看网站"})
		sqltest.Require(t, err)
		work = sqltest.ClaimDelegationFixture(t, store, ctx, work.ID)
		result, err := manager.OpenApproved(ctx, session.ID, work.ID, record.NewID(), "", "https://example.com/", "https://example.com")
		sqltest.Require(t, err)
		runs = append(runs, result.Run)
		failure := ""
		if i == 2 {
			failure = "failed"
		}
		sqltest.Require(t, store.Finish(ctx, work, "", failure))
	}
	get := func(i int) bc.Snapshot {
		t.Helper()
		run, err := manager.Get(ctx, session.ID, runs[i].ID)
		sqltest.Require(t, err)
		return run
	}
	watch, err := manager.SubscribeFrames(ctx, session.ID, runs[0].ID, bc.StreamObserve, 0)
	sqltest.Require(t, err)
	defer watch.Close()
	_, err = manager.Act(ctx, session.ID, runs[1].ID, bc.User, bc.Action{Kind: "takeover", Revision: get(1).Revision})
	sqltest.Require(t, err)
	if _, ok := manager.DirectoryAvailability(); !ok {
		t.Fatal("idle windows should be replaceable")
	}
	open := func() error {
		_, _, err := manager.OpenManual(ctx, session.ID, record.NewID())
		return err
	}
	sqltest.Require(t, open())
	if oldest := get(2); oldest.Status != bc.Closed || oldest.Reason != "work_failed" || !oldest.PreviewAvailable || get(3).Status != bc.Ready {
		t.Fatalf("wrong idle window reclaimed: %+v", oldest)
	}
	var group sync.WaitGroup
	const count = 8
	done := make(chan error, count)
	for range count {
		group.Go(func() { done <- open() })
	}
	group.Wait()
	close(done)
	created := 0
	for err := range done {
		if err == nil {
			created++
		} else if !errors.Is(err, bc.ErrCapacity) {
			t.Fatal(err)
		}
	}
	if created != 1 || get(0).Status != bc.Ready || get(1).Controller != bc.User || get(3).Reason != "work_completed" {
		t.Fatalf("concurrent admissions=%d windows=%+v", created, []bc.Snapshot{get(0), get(1), get(3)})
	}
	if _, ok := manager.DirectoryAvailability(); ok {
		t.Fatal("no reclaimable window")
	}
	watch.Close()
	sqltest.Require(t, open())
	if get(0).Reason != "work_completed" {
		t.Fatal("viewer release did not make space")
	}
}

func TestBrowserDirectHandoffKeepsOneCard(t *testing.T) {
	store, ctx := sqltest.Database(t)
	lifetime, cancel := context.WithCancel(ctx)
	manager := browser.New(lifetime, store, &sqltest.BrowserFixture{})
	defer func() { cancel(); manager.Wait() }()
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	w, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "打开网页并查看"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, store, ctx, w.ID)
	id := record.NewID()
	_, err = manager.OpenApproved(ctx, session.ID, w.ID, id, "", "https://example.com/", "https://example.com")
	sqltest.Require(t, err)
	reg := tools.New(store, nil, nil, nil, manager, nil)
	result := sqltest.Invoke(reg, ctx, w, tool.Call{ToolCall: llm.ToolCall{ID: "pass", Name: "browser.browse", Arguments: `{"task_id":"` + id + `","title":"查看","task":"查看网页"}`}, Step: 1})
	run, err := manager.Get(ctx, session.ID, id)
	if err != nil || run.WorkID == w.ID || run.WorkStatus != "queued" {
		t.Fatal(result, run, err)
	}
	messages, err := store.Messages(ctx, session.ID, 10)
	if err != nil || len(messages) != 2 || !messages[1].BrowserCard() || messages[1].Cards[0].ID != id {
		t.Fatal(messages, err)
	}
}

func TestBrowserWindowClosedByLaterChatTurn(t *testing.T) {
	store, ctx := sqltest.Database(t)
	lifetime, cancel := context.WithCancel(ctx)
	manager := browser.New(lifetime, store, &sqltest.BrowserFixture{})
	defer func() { cancel(); manager.Wait() }()
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	turn := func() workdata.Work {
		w, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "管理窗口"})
		sqltest.Require(t, err)
		return sqltest.ClaimDelegationFixture(t, store, ctx, w.ID)
	}
	first := turn()
	id := record.NewID()
	opened, err := manager.OpenApproved(ctx, session.ID, first.ID, id, "", "https://example.com/", "https://example.com")
	sqltest.Require(t, err)
	before, err := store.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	sqltest.Require(t, store.Finish(ctx, first, "", ""))
	after, err := store.Events(ctx, session.ID, before[len(before)-1].Seq, 100)
	sqltest.Require(t, err)
	updates := 0
	for _, event := range after {
		if event.Type == "browser.updated" && event.WorkID == first.ID {
			updates++
		}
	}
	ready, err := manager.Get(ctx, session.ID, id)
	if err != nil || updates != 1 || ready.WorkStatus != "completed" || ready.Revision != opened.Run.Revision {
		t.Fatal(updates, ready, err)
	}
	r := tools.New(store, nil, nil, nil, manager, nil)
	result := sqltest.Invoke(r, ctx, turn(), tool.Call{ToolCall: llm.ToolCall{ID: "close", Name: "browser.manage_windows", Arguments: `{"action":"close","task_id":"` + id + `"}`}})
	run, err := manager.Get(ctx, session.ID, id)
	if err != nil || run.Status != bc.Closed || run.Reason != "" {
		t.Fatal(result, run, err)
	}
}
