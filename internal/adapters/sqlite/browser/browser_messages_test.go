package browser_test

import (
	"context"
	"errors"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/capabilities/browser"
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func claimBrowserChild(t *testing.T, store *sqlite.Store, parent workdata.Work, title, window string) workdata.Work {
	t.Helper()
	input := workdata.Submission{
		ID: recorderr.NewID(), SessionID: parent.SessionID, ParentID: parent.ID, Kind: "subagent",
		DelegationRole: workdata.DelegationBrowser, DelegationTitle: title, Text: "查看网站", BrowserBinding: workdata.BrowserBinding{BrowserWindowID: window},
	}
	child, err := sqltest.SubmitDelegation(store, t.Context(), parent, input)
	sqltest.Require(t, err)
	if window != "" {
		_, err = sqltest.SubmitDelegation(store, t.Context(), parent, input)
		sqltest.Require(t, err)
	}
	return sqltest.ClaimDelegationFixture(t, store, t.Context(), child.ID)
}

func TestBrowserMessageCardsAndReplay(t *testing.T) {
	store, ctx := sqltest.Database(t)
	lifetime, cancel := context.WithCancel(ctx)
	manager := browser.New(lifetime, store, &sqltest.BrowserFixture{})
	defer func() { cancel(); manager.Wait() }()
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	const phone = "d6d60d66-9253-4748-b3d7-39e7f0bfedb0"
	_, err = store.Pool.ExecContext(ctx, `INSERT INTO ios_installations(installation_id,token_sha256,alarmkit_authorization) VALUES(?,lower(hex(zeroblob(32))),'denied')`, phone)
	sqltest.Require(t, err)
	_, err = store.Pool.ExecContext(ctx, `INSERT INTO ios_notification_settings(installation_id,is_enabled,os_authorization,device_token) VALUES(?,true,'authorized',?)`, phone, []byte("token"))
	sqltest.Require(t, err)
	_, err = store.Pool.ExecContext(ctx, `INSERT INTO web_push_subscriptions(subscription_id,endpoint,subscription_json,is_enabled) VALUES('test','https://push.example.org/test','{}',1)`)
	sqltest.Require(t, err)
	messages := func(want int) []chatdata.Message {
		t.Helper()
		got, err := store.Messages(ctx, session.ID, 20)
		sqltest.Require(t, err)
		if len(got) != want {
			t.Fatalf("want %d messages, got %+v", want, got)
		}
		return got
	}
	const rawURL = "https://example.com/private-path?code=private-query#private-fragment"
	parent, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: rawURL})
	sqltest.Require(t, err)
	parent = sqltest.ClaimDelegationFixture(t, store, ctx, parent.ID)
	sqltest.Require(t, store.PublishIntermediateMessage(ctx, parent, 1, "正在打开。"))
	child := claimBrowserChild(t, store, parent, "查询登录状态", "")
	id := recorderr.NewID()
	opened, err := manager.OpenApproved(ctx, session.ID, child.ID, id, "", rawURL, "https://example.com")
	sqltest.Require(t, err)
	got := messages(3)
	if got[0].Text != rawURL || len(got[0].Cards) != 1 || got[0].Cards[0].URL != "https://example.com" || got[1].Text != "正在打开。" ||
		!got[2].BrowserCard() || opened.Run.Status != browsercontract.Ready || !slices.Contains(opened.Run.AllowedActions, "takeover") {
		t.Fatalf("expected a link, acknowledgement and usable card: %+v / %+v", got, opened.Run)
	}
	card := got[2].Cards[0]
	if card.ID != id || card.Title != "查询登录状态" || card.Summary != "example.com" || card.URL != "https://example.com" {
		t.Fatalf("card: %+v", card)
	}
	preview, err := store.PrimarySession(ctx)
	sqltest.Require(t, err)
	if preview.LastMessage == nil || preview.LastMessage.Text != card.Title || preview.LastMessage.FromUser {
		t.Fatalf("preview: %+v", preview.LastMessage)
	}
	memory, err := store.MemoryMessages(ctx, memorydata.MemoryWindow{Session: session.ID})
	sqltest.Require(t, err)
	if len(memory) != 2 || memory[1].Text != got[1].Text {
		t.Fatalf("card entered memory: %+v", memory)
	}
	hits, err := store.SearchMessages(ctx, card.Title, 10)
	sqltest.Require(t, err)
	if len(hits) != 0 {
		t.Fatalf("card title became searchable message text: %+v", hits)
	}
	if err := store.DeleteMessage(ctx, session.ID, got[2].ID); !errors.Is(err, recorderr.ErrInvalid) {
		t.Fatalf("deleting assistant card: %v", err)
	}
	_, err = manager.OpenApproved(ctx, session.ID, child.ID, id, "", rawURL, "https://example.com")
	sqltest.Require(t, err)
	before, err := store.Events(ctx, session.ID, 0, 100)
	sqltest.Require(t, err)
	if n := len(before); n < 2 || before[n-2].Type != "browser.updated" || before[n-2].WorkID != child.ID ||
		sqltest.EventMessage(t, before[n-1]).ID != got[2].ID || before[n-1].WorkID != "" {
		t.Fatalf("window update and independent message: %+v", before)
	}
	observed, err := manager.Act(ctx, session.ID, id, browsercontract.Assistant, browsercontract.Action{Kind: "observe"})
	sqltest.Require(t, err)
	if observed.Run.Revision <= opened.Run.Revision {
		t.Fatal("observation no longer invalidates stale actions")
	}
	after, err := store.Events(ctx, session.ID, before[len(before)-1].Seq, 100)
	sqltest.Require(t, err)
	if len(after) != 0 {
		t.Fatalf("unchanged observe appended stream events: %+v", after)
	}

	sqltest.Require(t, store.Finish(ctx, parent, "", ""))
	sqltest.Require(t, store.Finish(ctx, child, `{"status":"needs_input","reason":"sign_in","summary":"需要登录"}`, "browser_report_needs_input: sign_in"))
	publication := sqltest.AssertDelegationCount(t, store, ctx, parent.ID, 1)
	publication = sqltest.ClaimDelegationFixture(t, store, ctx, publication.ID)
	replies := []chatdata.QuickReplyOption{{ID: recorderr.NewID(), Text: "Read more"}, {ID: recorderr.NewID(), Text: "Close it"}}
	sqltest.Require(t, store.FinishWithQuickReplies(ctx, publication, "请接管浏览器登录。", replies))
	summary := messages(4)[3]
	if len(summary.Cards) != 0 || summary.QuickReplies == nil || !slices.Equal(summary.QuickReplies.Options, replies) {
		t.Fatalf("summary: %+v", summary)
	}
	for _, table := range []string{"ios_notifications", "web_push_deliveries"} {
		var n int
		var seq int64
		sqltest.Require(t, store.Pool.QueryRowContext(ctx, "SELECT count(*),max(event_seq) FROM "+table).Scan(&n, &seq))
		if n != 1 || seq != summary.Seq {
			t.Fatalf("%s delivered %d messages through %d", table, n, seq)
		}
	}

	pending, err := manager.Get(ctx, session.ID, card.ID)
	sqltest.Require(t, err)
	if pending.WorkStatus != "failed" || pending.Status != browsercontract.WaitingForUser || !slices.Contains(pending.AllowedActions, "takeover") {
		t.Fatalf("cannot take over from the message: %+v", pending)
	}
	owned, err := manager.Act(ctx, session.ID, card.ID, browsercontract.User, browsercontract.Action{Kind: "takeover", Revision: pending.Revision})
	sqltest.Require(t, err)
	returned, err := manager.Act(ctx, session.ID, card.ID, browsercontract.User, browsercontract.Action{Kind: "return", Revision: owned.Run.Revision})
	sqltest.Require(t, err)
	next := sqltest.ClaimDelegationFixture(t, store, ctx, returned.Run.WorkID)
	if next.ParentID != child.ID || next.DelegationRecipientID != parent.ID || next.BrowserWindowID != card.ID {
		t.Fatalf("unexpected resumed assignment: %+v", next)
	}
	sqltest.Require(t, store.Finish(ctx, next, `{"status":"completed","summary":"登录成功"}`, ""))
	final := sqltest.AssertDelegationCount(t, store, ctx, parent.ID, 2)
	sqltest.Require(t, store.Finish(ctx, sqltest.ClaimDelegationFixture(t, store, ctx, final.ID), "登录成功。", ""))
	if last := messages(5)[4]; last.Text != "登录成功。" || len(last.Cards) != 0 {
		t.Fatalf("unexpected card after return: %+v", last)
	}

	followup, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "继续查看这个窗口"})
	sqltest.Require(t, err)
	followup = sqltest.ClaimDelegationFixture(t, store, ctx, followup.ID)
	history, err := store.HistoryForWork(ctx, followup, 20)
	sqltest.Require(t, err)
	items := workdata.ConversationHistory(history)
	if len(items) != 5 || items[2].Role != "assistant" || !items[2].Quoted || !strings.Contains(items[2].Text(), "已在聊天里显示浏览器卡片") || !strings.Contains(items[2].Text(), id) {
		t.Fatalf("model history: %+v", items)
	}
	reused := claimBrowserChild(t, store, followup, "查看订单", id)
	_, err = sqltest.BrowserInput(store, ctx, followup, id, recorderr.NewID(), "只看本周")
	sqltest.Require(t, err)
	got = messages(7)
	if !got[6].BrowserCard() || got[6].Cards[0].ID != id || got[6].Cards[0].Title != "查看订单" || got[6].ID == got[2].ID || reused.BrowserWindowID != id {
		t.Fatalf("new delegation and subsequent input: %+v", got)
	}

	peer, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer peer.Close()
	restarted := browser.New(ctx, peer, nil)
	sqltest.Require(t, restarted.Recover(ctx))
	latest, err := restarted.Get(ctx, session.ID, card.ID)
	sqltest.Require(t, err)
	cold, err := peer.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if latest.Status != browsercontract.Interrupted || len(cold) != len(got) {
		t.Fatalf("restart: %+v / %+v", latest, cold)
	}
	api := server.New(peer, server.Config{Browser: restarted})
	for _, index := range []int{2, 6} {
		if cold[index].ID != got[index].ID || !slices.Equal(cold[index].Cards, got[index].Cards) {
			t.Fatalf("changed window card after restart: %+v", cold[index])
		}
		sqltest.ReadMessageReplySSE(t, ctx, api, session.ID, cold[index])
	}
}

func TestVoiceBrowserWindowsAndFailedLaunch(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	call := voice.Session{SessionID: session.ID, CallID: recorderr.NewID()}
	sqltest.Require(t, store.BeginVoiceTranscript(ctx, call, voice.Context{}))
	sqltest.Require(t, store.ApplyVoiceTranscript(ctx, call, voice.Event{ID: "asr", Type: "user.final", ItemID: "u", Text: "查看网站"}))
	id, err := store.SubmitVoiceTask(ctx, call, "tool", "u", "查看网站")
	sqltest.Require(t, err)
	parent := sqltest.ClaimDelegationFixture(t, store, ctx, id)
	child := claimBrowserChild(t, store, parent, "", "")
	lifetime, cancel := context.WithCancel(ctx)
	fail := true
	manager := browser.New(lifetime, store, browserLauncherFunc(func(context.Context) (browsercontract.Engine, error) {
		if fail {
			return nil, browsercontract.ErrUnavailable
		}
		return &sqltest.BrowserFixture{}, nil
	}))
	defer func() { cancel(); manager.Wait() }()
	open := func(id, title string) error {
		_, err := manager.OpenApproved(ctx, session.ID, child.ID, id, title, "https://example.com/", "https://example.com")
		return err
	}
	if open(recorderr.NewID(), "failed") == nil {
		t.Fatal("launch succeeded")
	}
	fail = false
	a, b := recorderr.NewID(), recorderr.NewID()
	sqltest.Require(t, open(a, "  Page   A "))
	sqltest.Require(t, open(b, "https://example.com/secret"))
	got, err := store.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(got) != 3 || !got[1].BrowserCard() || !got[2].BrowserCard() || got[1].Cards[0].ID != a || got[2].Cards[0].ID != b ||
		got[1].Cards[0].Title != "Page A" || got[2].Cards[0].Title != "example.com" {
		t.Fatalf("voice cards: %+v", got)
	}
}

func TestBrowserCardScopeAndAtomicity(t *testing.T) {
	store, ctx := sqltest.Database(t)
	session, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	parent, err := store.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "查看网站"})
	sqltest.Require(t, err)
	child := workdata.Submission{SessionID: session.ID, ParentID: parent.ID, DelegationRecipientID: parent.ID,
		Kind: "subagent", DelegationDepth: 1, DelegationRole: workdata.DelegationBrowser, Text: "查看网站"}
	start := func(input workdata.Submission) browsercontract.Run {
		t.Helper()
		input.ID = recorderr.NewID()
		sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error { return transaction.Submit(ctx, tx, input, &workdata.Work{}) }))
		run, err := store.CreateBrowserRun(ctx, browsercontract.Run{SessionID: session.ID, ID: recorderr.NewID(), WorkID: input.ID,
			Controller: browsercontract.Assistant, Status: browsercontract.Starting, ExpiresAt: time.Now().Add(time.Hour)})
		sqltest.Require(t, err)
		run.Status = browsercontract.Ready
		return run
	}
	background, scheduled, builder := child, child, child
	background.BackgroundSilent, scheduled.Scheduled, builder.DelegationRole = true, true, workdata.DelegationAppBuilder
	for _, input := range []workdata.Submission{background, scheduled, builder} {
		_, err = store.UpdateBrowserRun(ctx, start(input))
		sqltest.Require(t, err)
	}
	run := start(child)
	_, err = store.Pool.ExecContext(ctx, `CREATE TRIGGER reject_card BEFORE INSERT ON message_parts BEGIN SELECT RAISE(ABORT,'no card'); END`)
	sqltest.Require(t, err)
	if _, err = store.UpdateBrowserRun(ctx, run); err == nil {
		t.Fatal("ready committed without its card")
	}
	_, err = store.Pool.ExecContext(ctx, "DROP TRIGGER reject_card")
	sqltest.Require(t, err)
	ready, err := store.UpdateBrowserRun(ctx, run)
	sqltest.Require(t, err)
	ready.URL = "https://example.org/changed"
	_, err = store.UpdateBrowserRun(ctx, ready)
	sqltest.Require(t, err)
	got, err := store.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(got) != 2 || !got[1].BrowserCard() || got[1].Cards[0].ID != run.ID {
		t.Fatalf("side chat: %+v", got)
	}
}

func TestLinkReferenceUsesDisplayOrigin(t *testing.T) {
	for _, text := range []string{
		"Look at https://example.com/private",
		"javascript:alert(1)",
		"https://user:password@example.com/a",
		"https://example.com/a https://example.org/",
		"https://[fe80::1%25en0]/a",
	} {
		if card, ok := transaction.LinkReference(text); ok {
			t.Errorf("%q became a link reference: %+v", text, card)
		}
	}
	card, ok := transaction.LinkReference(" https://Example.COM:443/one?two=three#four \n")
	if !ok || card.URL != "https://example.com:443" || card.Title != "example.com" {
		t.Fatalf("display origin: %+v", card)
	}
}
