package integration_test

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestPCSessionLastMessageRespectsVisibleHistory(t *testing.T) {
	s, ctx := sqltest.Database(t)
	api := server.New(s, server.Config{})
	a, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "preview"})
	sqltest.Require(t, err)
	empty, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "empty"})
	sqltest.Require(t, err)
	stamp := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	put := func(session, id, role, text string, at time.Time) {
		t.Helper()
		sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
			return transaction.AppendEventAt(ctx, tx, session, "", "message.created", text, role, nil, id, at)
		}))
	}
	put(a.ID, "initial", "user", "第一条\n  消息", stamp)
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: a.ID, SourceMessageID: "initial"})
	sqltest.Require(t, err)
	put(a.ID, "answer", "assistant", "可见回复", stamp.Add(time.Second))
	put(a.ID, "hidden", "assistant", "PRIVATE-HIDDEN", stamp.Add(2*time.Second))
	_, err = s.Pool.ExecContext(ctx, `UPDATE chat_events SET visibility='hidden' WHERE message_id='hidden'`)
	sqltest.Require(t, err)
	put(a.ID, "deleted", "user", "PRIVATE-DELETED", stamp.Add(3*time.Second))
	sqltest.Require(t, s.DeleteMessage(ctx, a.ID, "deleted"))
	list := func() map[string]chatdata.Session {
		t.Helper()
		raw := sqltest.PCRequest(t, api, "GET", "/api/v1/sessions", "", 200)
		if strings.Contains(string(raw), "PRIVATE-") {
			t.Fatal(string(raw))
		}
		var items []chatdata.Session
		sqltest.Require(t, json.Unmarshal(raw, &items))
		m := map[string]chatdata.Session{}
		for _, v := range items {
			m[v.ID] = v
		}
		return m
	}
	got := list()
	if got[empty.ID].LastMessage != nil {
		t.Fatal("empty preview")
	}
	preview := got[a.ID].LastMessage
	if preview == nil || preview.Text != "可见回复" || preview.FromUser || !preview.CreatedAt.Equal(stamp.Add(time.Second)) {
		t.Fatal(preview)
	}
	preview = got[fork.ID].LastMessage
	if preview == nil || preview.Text != "第一条 消息" || !preview.FromUser {
		t.Fatal(preview)
	}
	put(a.ID, "long", "user", strings.Repeat("字", 300), stamp.Add(4*time.Second))
	preview = list()[a.ID].LastMessage
	if len([]rune(preview.Text)) != 201 || !strings.HasSuffix(preview.Text, "…") {
		t.Fatal(preview)
	}
	sqltest.Require(t, s.DeleteMessage(ctx, a.ID, "initial"))
	if list()[fork.ID].LastMessage != nil {
		t.Fatal("fork leaked deleted source")
	}
}

func TestPCIdeaMenusPersistAndFilterWithoutDeletingResults(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	proposal := sqltest.PersonalizedFixture()
	sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
		return ideasstore.ApplyProactiveIdeas(ctx, tx, primary.ID, []ideasdata.Proposal{proposal}, time.Now())
	}))
	id := ideasstore.PersonalizedIdeaID(primary.ID, proposal.Key)
	api := server.New(s, server.Config{})
	list := func() []ideasdata.Summary {
		var v []ideasdata.Summary
		sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "GET", "/api/v1/ideas", "", 200), &v))
		return v
	}
	if len(list()) != 2 {
		t.Fatal(list())
	}
	sqltest.PCRequest(t, api, "POST", "/api/v1/ideas/"+id+"/feedback", `{"feedbackKind":"feedback_down","reason":"不想\n 继续"}`, 200)
	if len(list()) != 1 {
		t.Fatal(list())
	}
	sqltest.PCRequest(t, api, "POST", "/api/v1/ideas/"+id+"/feedback", `{"feedbackKind":"feedback_down","reason":"不想 继续"}`, 200)
	var reason string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT reason FROM idea_preferences WHERE idea_id=?1`, id).Scan(&reason))
	if reason != "不想 继续" {
		t.Fatal(reason)
	}
	sqltest.PCRequest(t, api, "POST", "/api/v1/ideas/"+id+"/feedback", `{"feedbackKind":"feedback_up"}`, 200)
	if len(list()) != 2 {
		t.Fatal(list())
	}
	// Dismissing a built card leaves its execution and artifact readable.
	execution, err := s.ExecuteIdea(ctx, id, ideasdata.ExecuteInput{SessionID: primary.ID, RequestID: "build-before-hide"})
	sqltest.Require(t, err)
	sqltest.PCRequest(t, api, "POST", "/api/v1/ideas/"+id+"/decision", `{"decision":"dismissed"}`, 200)
	if len(list()) != 1 {
		t.Fatal(list())
	}
	_, err = sqltest.ReadIdeaFixture(s, ctx, id, primary.ID, execution.ID)
	sqltest.Require(t, err)
	sqltest.PCRequest(t, api, "POST", "/api/v1/ideas/short-story-practice/decision", `{"decision":"dismissed"}`, 200)
	if len(list()) != 0 {
		t.Fatal(list())
	}
	sqltest.PCRequest(t, api, "POST", "/api/v1/ideas/missing/feedback", `{"feedbackKind":"feedback_down"}`, 404)
	sqltest.PCRequest(t, api, "POST", "/api/v1/ideas/"+id+"/feedback", `{"feedbackKind":"unknown"}`, 400)
	sqltest.PCRequest(t, api, "POST", "/api/v1/ideas/"+id+"/decision", `{"decision":"delete"}`, 400)
	// A different primary cannot vote on a former primary's private idea.
	_, err = s.Pool.ExecContext(ctx, `UPDATE session_settings SET is_primary=false WHERE session_id=?1`, primary.ID)
	sqltest.Require(t, err)
	_, err = s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sqltest.PCRequest(t, api, "POST", "/api/v1/ideas/"+id+"/feedback", `{"feedbackKind":"feedback_up"}`, 404)
}

func TestPCFeedOptionalWhyAndDeletionReconnectEvent(t *testing.T) {
	s, ctx := sqltest.Database(t)
	api := server.New(s, server.Config{})
	var snapshot feeddata.Snapshot
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "GET", "/api/v1/feed", "", 200), &snapshot))
	if len(snapshot.Posts) == 0 {
		t.Fatal("no intro")
	}
	id := snapshot.Posts[0].ID
	if snapshot.Posts[0].Origin != feeddata.OriginIntro || snapshot.Posts[0].Why != "" {
		t.Fatal(snapshot.Posts[0])
	}
	sqltest.PCRequest(t, api, "DELETE", "/api/v1/feed/posts/"+id, "", 204)
	sqltest.PCRequest(t, api, "DELETE", "/api/v1/feed/posts/"+id, "", 204)
	var after feeddata.Snapshot
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, api, "GET", "/api/v1/feed", "", 200), &after))
	for _, p := range after.Posts {
		if p.ID == id {
			t.Fatal("deleted post revived")
		}
	}
	instance := httptest.NewServer(api)
	defer instance.Close()
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(c, "GET", instance.URL+"/api/v1/feed/events", nil)
	sqltest.Require(t, err)
	req.Header.Set("Last-Event-ID", "0")
	resp, err := instance.Client().Do(req)
	sqltest.Require(t, err)
	defer resp.Body.Close()
	scanner := bufio.NewScanner(resp.Body)
	event := ""
	found := false
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(line, "event: ") {
			event = strings.TrimPrefix(line, "event: ")
		}
		if strings.HasPrefix(line, "data: ") {
			var e feeddata.Event
			sqltest.Require(t, json.Unmarshal([]byte(strings.TrimPrefix(line, "data: ")), &e))
			if e.Kind == "post_deleted" && e.PostID == id {
				if event != "feed.updated" || e.Revision <= snapshot.Revision {
					t.Fatal(line)
				}
				found = true
				break
			}
		}
	}
	if !found {
		t.Fatal("missing durable deletion", scanner.Err())
	}
}

func TestPCTaskDirectoryScheduleFields(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Title: "schedule"})
	sqltest.Require(t, err)
	due := time.Now().UTC().Add(24 * time.Hour).Truncate(time.Millisecond)
	for _, task := range []schedulesdata.Task{
		{ID: "once", SessionID: session.ID, Text: "once", Due: due, TimeZone: "Asia/Shanghai"},
		{ID: "calendar", SessionID: session.ID, Text: "daily", Due: due, Cron: "23 10 * * *", TimeZone: "Asia/Shanghai"},
		{ID: "interval", SessionID: session.ID, Text: "hourly", Due: due, Interval: 3600, TimeZone: "UTC"},
	} {
		_, err := s.CreateTask(ctx, task)
		sqltest.Require(t, err)
	}
	var snapshot struct{ Tasks []server.Task }
	sqltest.Require(t, json.Unmarshal(sqltest.PCRequest(t, server.New(s, server.Config{}), "GET", "/api/v1/tasks/directory", "", 200), &snapshot))
	if len(snapshot.Tasks) != 3 {
		t.Fatal(snapshot)
	}
	for _, task := range snapshot.Tasks {
		if task.Due.IsZero() || task.TimeZone == "" {
			t.Fatal(task)
		}
		switch task.ID {
		case "once":
			if task.Cron != "" || task.Interval != 0 {
				t.Fatal(task)
			}
		case "calendar":
			if task.Cron != "23 10 * * *" || task.Interval != 0 {
				t.Fatal(task)
			}
		case "interval":
			if task.Cron != "" || task.Interval != 3600 {
				t.Fatal(task)
			}
		}
	}
}

func TestPCIdeaPreferenceSurvivesReopenAndResetClearsIt(t *testing.T) {
	s, ctx := sqltest.Database(t)
	sqltest.Require(t, s.DecideIdea(ctx, "short-story-practice", ideasdata.DecisionInput{Decision: "dismissed"}))
	var path string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT file FROM pragma_database_list WHERE name='main'`).Scan(&path))
	reopened, err := sqlite.Open(ctx, path, policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	sqltest.Require(t, reopened.Migrate(ctx))
	list, err := reopened.IdeaCatalog(ctx)
	sqltest.Require(t, err)
	if len(list) != 0 {
		t.Fatal(list)
	}
	sqltest.Require(t, reopened.ResetUserState(ctx))
	list, err = reopened.IdeaCatalog(ctx)
	sqltest.Require(t, err)
	if len(list) != 1 {
		t.Fatal(list)
	}
}
