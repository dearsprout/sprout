package mailbox_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	test "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/mailbox"
	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	"github.com/dearsprout/sprout/internal/runtime/job"
)

type scriptedDriver struct {
	*driver
	count atomic.Int32
}

func (d *scriptedDriver) Open(_ context.Context, _ mb.Account) (mb.Inbox, error) {
	switch d.count.Add(1) {
	case 1:
		return &scriptedInbox{snapshots: []mb.Cursor{{Validity: 99, Next: 9}}, disconnect: true}, nil
	case 2:
		return &scriptedInbox{snapshots: []mb.Cursor{{Validity: 99, Next: 10}, {Validity: 100, Next: 23}, {Validity: 100, Next: 24}}}, nil
	default:
		return nil, mb.ErrLogin
	}
}

type scriptedInbox struct {
	disconnect bool
	snapshots  []mb.Cursor
}

func (b *scriptedInbox) Delivery() string           { return "idle" }
func (b *scriptedInbox) Select() (mb.Cursor, error) { return b.snapshots[0], nil }
func (b *scriptedInbox) UIDs(start, end uint32) ([]uint32, error) {
	var ids []uint32
	for i := start; i <= end; i++ {
		ids = append(ids, i)
	}
	return ids, nil
}
func (b *scriptedInbox) Read(uid uint32) (mb.Incoming, error) {
	if b.disconnect && uid == 8 {
		return mb.Incoming{}, mb.ErrNetwork
	}
	id := fmt.Sprintf("%d@test.example", uid)
	if uid == 9 {
		id = "7@test.example"
	}
	return mb.Incoming{UID: uid, MailboxMessage: mb.MailboxMessage{From: "external@example.org", Body: "资料", MessageID: id}}, nil
}
func (b *scriptedInbox) Wait(context.Context) error {
	if len(b.snapshots) == 1 {
		return mb.ErrLogin
	}
	b.snapshots = b.snapshots[1:]
	return nil
}
func (*scriptedInbox) Close() {}

type idleDriver struct {
	*driver
	*scriptedInbox
	waiting chan context.Context
}

func (d *idleDriver) Open(context.Context, mb.Account) (mb.Inbox, error) { return d, nil }
func (d *idleDriver) Wait(ctx context.Context) error {
	select {
	case d.waiting <- ctx:
	case <-ctx.Done():
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestMailboxRenameKeepsListener(t *testing.T) {
	s, d, _ := setup(t)
	source := &idleDriver{d, &scriptedInbox{snapshots: []mb.Cursor{{Validity: 99, Next: 7}}}, make(chan context.Context)}
	svc := mailbox.New(s, source, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); svc.Run(ctx) }()
	defer func() { cancel(); <-done }()
	var listener context.Context
	select {
	case listener = <-source.waiting:
	case <-ctx.Done():
		t.Fatal("listener did not start")
	}
	before, err := s.Account(ctx)
	test.Require(t, err)
	name := "小芽"
	paused := false
	_, err = svc.Update(ctx, mb.MailboxPatch{SenderName: &name, Paused: &paused, OwnerAddresses: &before.OwnerAddresses})
	test.Require(t, err)
	after, err := s.Account(ctx)
	test.Require(t, err)
	if listener.Err() != nil || after.Version != before.Version || after.Cursor != before.Cursor || !after.LastSyncedAt.Equal(*before.LastSyncedAt) || after.SenderName != name {
		t.Fatal("rename interrupted IMAP or moved the checkpoint")
	}
	test.Require(t, s.SyncMailbox(ctx, before, nil))
	state, err := svc.Status(ctx)
	test.Require(t, err)
	if state.SenderName != name {
		t.Fatal("listener overwrote sender name")
	}
}

func TestMailboxReconnectUIDResetAndAuthStop(t *testing.T) {
	s, d, _ := setup(t)
	source := &scriptedDriver{driver: d}
	var reviews atomic.Int32
	svc := mailbox.New(s, source, func(_ context.Context, _, text string) error {
		if !strings.Contains(text, "资料") {
			t.Error("missing external review")
		}
		reviews.Add(1)
		return nil
	})
	ctx, cancel := context.WithTimeout(t.Context(), 7*time.Second)
	done := make(chan struct{})
	go func() { defer close(done); svc.Run(ctx) }()
	defer func() { cancel(); <-done }()
	for {
		a, err := s.Account(ctx)
		test.Require(t, err)
		if a.ErrorCode == "auth_failed" {
			if a.State != "error" || a.Validity != 100 || a.Next != 24 || a.Delivery != "idle" {
				t.Fatal("bad checkpoint", a)
			}
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	page, err := svc.Threads(ctx, "", 30)
	test.Require(t, err)
	if len(page.Items) != 3 || reviews.Load() < 3 || source.count.Load() != 2 {
		t.Fatal(len(page.Items), reviews.Load(), source.count.Load())
	}
	var ids string
	test.Require(t, s.Pool.QueryRowContext(ctx, "SELECT group_concat(uid,',') FROM (SELECT uid FROM mailbox_messages ORDER BY message_seq)").Scan(&ids))
	if ids != "7,8,23" {
		t.Fatal("missed UID or reprocessed old mail", ids)
	}
	if _, err = s.Claim(ctx, "none", time.Second); !errors.Is(err, job.ErrNoWork) {
		t.Fatal("external mail triggered work", err)
	}
	var count int
	test.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM messages").Scan(&count))
	if count != 0 {
		t.Fatal("external mail leaked to main")
	}
	if err = svc.Unbind(ctx); err != nil {
		t.Fatal(err)
	}
}
func TestMailboxCursorRollsBackWithMessage(t *testing.T) {
	s, _, _ := setup(t)
	ctx := t.Context()
	a, err := s.Account(ctx)
	test.Require(t, err)
	bad := mb.Incoming{UID: 7, MailboxMessage: mb.MailboxMessage{ID: "bad", Source: "external", Status: "invalid", ReceivedAt: time.Now()}}
	a.Next = 8
	if err = s.SyncMailbox(ctx, a, &bad); err == nil {
		t.Fatal("missing message constraint")
	}
	saved, err := s.Account(ctx)
	test.Require(t, err)
	if saved.Next != 7 {
		t.Fatal(saved.Next)
	}
	receive(t, s, "retry@x", "external")
}
