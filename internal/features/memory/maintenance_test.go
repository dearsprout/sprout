package memory

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/capabilities/sandbox/persona"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

func TestMemoryScheduleVisibleConversationQuietReviewAndNight(t *testing.T) {
	ctx := t.Context()
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "memory.db"), nil)
	require(err)
	defer s.Close()
	require(s.Migrate(ctx))
	primary, err := s.EnsurePrimarySession(ctx)
	require(err)
	_, err = s.SetUserTimeZone(ctx, "Asia/Shanghai", 0)
	require(err)
	loc, _ := time.LoadLocation("Asia/Shanghai")
	now := time.Date(2026, 12, 16, 23, 50, 0, 0, loc)
	add := func(text string, at time.Time, deleted bool) {
		require(s.Write(ctx, func(tx *common.Tx) error {
			id := recorderr.NewID()
			if err := transaction.AppendEventAt(ctx, tx, primary.ID, "", "message.created", text, "user", nil, id, at); err != nil {
				return err
			}
			if deleted {
				_, err := tx.ExecContext(ctx, "UPDATE messages SET deleted_at=utc_now() WHERE message_id=?", id)
				return err
			}
			return nil
		}))
	}
	home := t.TempDir()
	docs := newTestFiles(home)
	_, err = docs.SavePersonaDocument(persona.UserDocument, "# 用户\n- 喜欢红色\n", "missing")
	require(err)
	calls := 0
	monitor := memoryMonitor{store: s, docs: docs, propose: func(ctx context.Context, input string) (string, error) {
		calls++
		var request struct {
			Mode     string
			Messages []memorydata.MemoryMessage
		}
		require(json.Unmarshal([]byte(input), &request))
		if strings.Contains(input, "已删除") || len(request.Messages) != 2 {
			t.Fatal(input)
		}
		seq := request.Messages[1].Seq
		if request.Mode == "review" {
			return fmt.Sprintf(`{"facts":[],"changes":[{"file":"USER.md","line":2,"before":"- 喜欢红色","after":"- 喜欢蓝色","source":%d}]}`, seq), nil
		}
		return fmt.Sprintf(`{"facts":[{"source":%d,"text":"蓝色"}],"changes":[{"file":"MEMORY.md","line":0,"before":"","after":"保持简短","source":%d}]}`, seq, seq), nil
	}}
	require(monitor.tick(ctx, now, memorydata.Review))
	add("现在喜欢蓝色", now, false)
	add("已删除", now.Add(time.Minute), true)
	add("今后保持简短", now.Add(3*time.Minute), false)
	require(monitor.tick(ctx, now.Add(7*time.Minute), memorydata.Review))
	if calls != 0 {
		t.Fatal("early review")
	}
	require(monitor.tick(ctx, now.Add(8*time.Minute), memorydata.Review))
	if calls != 1 {
		t.Fatal("missing review", calls)
	}
	doc, err := docs.ReadPersonaDocument(persona.UserDocument)
	if err != nil || !strings.Contains(doc.Markdown, "喜欢蓝色") {
		t.Fatal(doc, err)
	}
	path := filepath.Join(home, "memory", "2026-12-16.md")
	prior, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(prior), "红色") {
		t.Fatal(string(prior), err)
	}
	due := time.Date(2026, 12, 17, 2, 30, 0, 0, loc)
	monitor = memoryMonitor{store: s, docs: docs, propose: monitor.propose}
	require(monitor.tick(ctx, due.Add(-time.Second), memorydata.Nightly))
	if calls != 1 {
		t.Fatal("premature nightly")
	}
	require(monitor.tick(ctx, due, memorydata.Nightly))
	require(monitor.tick(ctx, due.Add(time.Minute), memorydata.Nightly))
	log, err := os.ReadFile(path)
	if err != nil || calls != 2 || !strings.HasPrefix(string(log), string(prior)) || strings.Count(string(log), "蓝色") != 1 {
		t.Fatal(calls, err, string(log))
	}
	hits, err := docs.SearchMemory(ctx, "蓝色")
	if err != nil || len(hits) != 2 {
		t.Fatal(hits, err)
	}
	for _, hit := range hits {
		got, err := docs.MemoryLine(hit.ID)
		if err != nil || got != hit {
			t.Fatal(got, err)
		}
	}
	history, err := s.Messages(ctx, primary.ID, 100)
	if err != nil || len(history) != 3 {
		t.Fatal("maintenance published a message", err, len(history))
	}
}

func TestMemoryDueFollowsLocalCalendar(t *testing.T) {
	zone, _ := time.LoadLocation("America/New_York")
	d := time.Date(2026, 10, 31, 0, 0, 0, 0, zone)
	if got := memoryDue(d); got.Format(time.RFC3339) != "2026-11-01T02:30:00-05:00" {
		t.Fatal(got)
	}
}

func TestMemoryRetryLimitsSurviveRestartAndPreserveUnreadDays(t *testing.T) {
	ctx := t.Context()
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	home := t.TempDir()
	open := func() *sqlite.Store {
		s, err := sqlite.Open(ctx, filepath.Join(home, "memory.db"), nil)
		require(err)
		require(s.Migrate(ctx))
		t.Cleanup(s.Close)
		return s
	}
	s := open()
	primary, err := s.EnsurePrimarySession(ctx)
	require(err)
	_, err = s.SetUserTimeZone(ctx, "Asia/Shanghai", 0)
	require(err)
	loc, err := time.LoadLocation("Asia/Shanghai")
	require(err)
	now := time.Date(2026, 12, 24, 2, 30, 0, 0, loc)
	add := func(text string, at time.Time) int64 {
		require(s.Write(ctx, func(tx *common.Tx) error {
			return transaction.AppendEventAt(ctx, tx, primary.ID, "", "message.created", text, "user", nil, recorderr.NewID(), at)
		}))
		heads, err := s.MemoryHeads(ctx)
		require(err)
		return heads[0].Seq
	}
	through := add("已经处理", now.Add(-5*time.Hour))
	seq := add("未处理的后半页", now.Add(-4*time.Hour))
	require(s.SaveMemoryProgress(ctx, memorydata.MemoryProgress{Day: "2026-12-23", Through: through, Reviewed: map[string]int64{primary.ID: seq}}))
	const ok = `{"facts":[],"changes":[]}`
	var nights, reviews int
	propose := func(_ context.Context, input string) (string, error) {
		if strings.Contains(input, "已经处理") {
			t.Fatal("replayed the previous page")
		}
		if strings.Contains(input, `"mode":"review"`) {
			reviews++
			if reviews == 1 || strings.Contains(input, "新消息") {
				return ok, nil
			}
			return "", context.DeadlineExceeded
		}
		nights++
		if nights <= 4 && !strings.Contains(input, "未处理的后半页") {
			t.Fatal("lost pending page")
		}
		if nights <= 3 {
			return "", context.DeadlineExceeded
		}
		if nights == 5 && (!strings.Contains(input, "新消息") || strings.Contains(input, "后半页")) {
			t.Fatal("wrong catch-up window")
		}
		return ok, nil
	}
	m := &memoryMonitor{store: s, docs: newTestFiles(home)}
	for _, deferred := range []error{errMemoryBusy, errMemoryChanged, persona.ErrPersonaDocumentChanged} {
		m.propose = func(context.Context, string) (string, error) { return "", deferred }
		if err := m.tick(ctx, now, memorydata.Nightly); !errors.Is(err, deferred) {
			t.Fatalf("deferral consumed retry budget: %v", err)
		}
	}
	m.propose = propose
	restart := func() {
		s.Close()
		s = open()
		m = &memoryMonitor{store: s, docs: newTestFiles(home), propose: propose}
	}
	timeout := func(at time.Time, mode string) {
		t.Helper()
		if err := m.tick(ctx, at, mode); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected %s attempt at %v: %v", mode, at, err)
		}
	}
	timeout(now, memorydata.Nightly)
	add("夜间重试期间的对话", now)
	require(m.tick(ctx, now.Add(memoryQuiet), memorydata.Review))
	if reviews != 1 {
		t.Fatal("review deferred by nightly failure")
	}
	restart()
	require(m.tick(ctx, now.Add(14*time.Minute), memorydata.Nightly))
	timeout(now.Add(16*time.Minute), memorydata.Nightly)
	timeout(now.Add(32*time.Minute), memorydata.Nightly)
	add("回看失败", now.Add(33*time.Minute))
	for i := range 3 {
		timeout(now.Add(time.Duration(40+i*16)*time.Minute), memorydata.Review)
	}
	restart()
	next := now.AddDate(0, 0, 1)
	for _, mode := range []string{memorydata.Review, memorydata.Nightly} {
		require(m.tick(ctx, now.Add(2*time.Hour), mode))
	}
	p, err := s.MemoryProgress(ctx)
	require(err)
	if nights != 3 || reviews != 4 || p.Day != "2026-12-23" || p.Through != through ||
		!p.NightlyRetry.Next.Equal(next) || p.ReviewRetries[primary.ID].Failures != 3 {
		t.Fatalf("nightly=%d review=%d progress=%+v", nights, reviews, p)
	}
	last := add("新消息", now.Add(3*time.Hour))
	require(m.tick(ctx, now.Add(3*time.Hour+memoryQuiet), memorydata.Review))
	require(m.tick(ctx, next.Add(-time.Second), memorydata.Nightly))
	require(m.tick(ctx, next, memorydata.Nightly))
	require(m.tick(ctx, next.Add(memoryPoll), memorydata.Nightly))
	p, err = s.MemoryProgress(ctx)
	require(err)
	if nights != 5 || reviews != 5 || p.Day != "2026-12-25" || p.Through != 0 || p.Reviewed[primary.ID] != last ||
		p.NightlyRetry.Failures != 0 || len(p.ReviewRetries) != 0 {
		t.Fatalf("nightly=%d review=%d progress=%+v", nights, reviews, p)
	}
}

func TestMemoryDeferredLogsEachFailureWithoutPrivateText(t *testing.T) {
	var out bytes.Buffer
	ctx := telemetry.WithLogger(t.Context(), slog.New(slog.NewTextHandler(&out, nil)))
	err := errors.Join(
		&memoryFailure{memorydata.Nightly, "observe", fmt.Errorf("PRIVATE: %w", context.DeadlineExceeded)},
		&memoryFailure{memorydata.Review, "recheck_head", errMemoryBusy},
		&memoryFailure{memorydata.Review, "apply_proposal", persona.ErrPersonaDocumentChanged},
	)
	logMemoryDeferred(ctx, err, 15*time.Minute)
	for _, want := range []string{"mode=nightly stage=observe", "causes=timeout", "mode=review stage=recheck_head reason=head_changed_or_busy", "reason=document_version_changed", "retry=15m0s"} {
		if !strings.Contains(out.String(), want) {
			t.Fatal(want, out.String())
		}
	}
	if strings.Contains(out.String(), "PRIVATE") || strings.Contains(out.String(), "joinError") {
		t.Fatal(out.String())
	}
}

func TestMemoryReviewDeletionSurvivesRestartAndBlocksNightlyReintroduction(t *testing.T) {
	ctx := t.Context()
	require := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	s, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "memory.db"), nil)
	require(err)
	defer s.Close()
	require(s.Migrate(ctx))
	primary, err := s.EnsurePrimarySession(ctx)
	require(err)
	day := time.Date(2026, 12, 16, 14, 0, 0, 0, time.UTC)
	home := t.TempDir()
	docs := newTestFiles(home)
	_, err = docs.SavePersonaDocument(persona.MemoryDocument, "保留\n删除备注\n", "missing")
	require(err)
	require(s.Write(ctx, func(tx *common.Tx) error {
		for i, txt := range []string{"请忘掉这件事", "删除备注", "无关的新事实"} {
			role := "user"
			if i == 1 {
				role = "assistant"
			}
			if err := transaction.AppendEventAt(ctx, tx, primary.ID, "", "message.created", txt, role, nil, recorderr.NewID(), day.Add(time.Duration(i)*time.Second)); err != nil {
				return err
			}
		}
		return nil
	}))
	msgs, err := s.MemoryMessages(ctx, memorydata.MemoryWindow{Session: primary.ID})
	require(err)
	if len(msgs) != 3 {
		t.Fatal(len(msgs))
	}
	p := memorydata.MemoryProgress{Day: day.Format(time.DateOnly), Reviewed: map[string]int64{}}
	started, release := make(chan struct{}), make(chan struct{})
	review := memoryMonitor{store: s, docs: docs, propose: func(ctx context.Context, input string) (string, error) {
		if strings.Contains(input, `"mode":"nightly"`) {
			close(started)
			select {
			case <-release:
				return `{"facts":[],"changes":[]}`, nil
			case <-ctx.Done():
				return "", ctx.Err()
			}
		}
		return fmt.Sprintf(`{"facts":[],"changes":[{"file":"MEMORY.md","line":2,"before":"删除备注","after":"","source":%d}]}`, msgs[0].Seq), nil
	}}
	require(s.SaveMemoryProgress(ctx, p))
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- review.tick(wait, memoryDue(day), memorydata.Nightly) }()
	select {
	case <-started:
	case err := <-done:
		t.Fatal("nightly did not start", err)
	case <-wait.Done():
		t.Fatal(wait.Err())
	}
	require(review.tick(wait, memoryDue(day), memorydata.Review))
	close(release)
	if err := <-done; !errors.Is(err, errMemoryChanged) {
		t.Fatal("stale nightly proposal was not discarded", err)
	}
	p, err = s.MemoryProgress(ctx)
	require(err)
	if len(p.DeleteOnly) != 2 || p.NightlyRetry.Failures != 0 || p.Reviewed[primary.ID] != msgs[2].Seq {
		t.Fatal("missing review markers", p)
	}
	night := memoryMonitor{store: s, docs: newTestFiles(home), propose: func(_ context.Context, input string) (string, error) {
		if strings.Count(input, `"deleteOnly":true`) != 2 || strings.Contains(input, "请忘掉") || strings.Contains(input, "删除备注") {
			t.Fatal("lost deletion markers across restart")
		}
		return fmt.Sprintf(`{"facts":[{"source":%d,"text":"删除请求"},{"source":%d,"text":"删除备注"},{"source":%d,"text":"无关的新事实"}],"changes":[{"source":%d,"file":"USER.md","line":0,"before":"","after":"删除备注"}]}`, msgs[0].Seq, msgs[1].Seq, msgs[2].Seq, msgs[1].Seq), nil
	}}
	start := day.Truncate(24 * time.Hour)
	require(night.tick(ctx, memoryDue(start), memorydata.Nightly))
	p, err = s.MemoryProgress(ctx)
	require(err)
	if len(p.DeleteOnly) != 0 || p.Day != "2026-12-17" {
		t.Fatal("stale markers", p)
	}
	raw, err := os.ReadFile(filepath.Join(home, "memory", "2026-12-16.md"))
	require(err)
	_, notes, err := docs.ReadPersona()
	require(err)
	if strings.Contains(string(raw), "删除") || !strings.Contains(string(raw), "无关的新事实") || notes.Memory != "保留\n" || notes.User != "" {
		t.Fatal("deleted content revived", string(raw), notes)
	}
}
