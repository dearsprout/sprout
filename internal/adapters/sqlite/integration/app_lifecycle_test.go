package integration_test

import (
	"bytes"
	"encoding/json"
	"fmt"
	"mime"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	sqlite "github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	ideasstore "github.com/dearsprout/sprout/internal/adapters/sqlite/ideas"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/features/ideas"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func lifecycleRequest(t *testing.T, api http.Handler, method, path, body string, status int) *httptest.ResponseRecorder {
	t.Helper()
	w := sqltest.ReadingRequest(t.Context(), api, method, path, body)
	if w.Code != status {
		t.Fatalf("%s %s: got %d, want %d: %s", method, path, w.Code, status, w.Body)
	}
	return w
}

func lifecycleConflict(t *testing.T, api http.Handler, method, id, body, code, reason string) {
	t.Helper()
	w := lifecycleRequest(t, api, method, "/api/v1/sessions/"+id, body, http.StatusConflict)
	var reply struct{ Code, Error string }
	sqltest.Require(t, json.Unmarshal(w.Body.Bytes(), &reply))
	if reply.Code != code || !strings.Contains(reply.Error, reason) {
		t.Fatalf("conflict = %+v, want %s containing %q", reply, code, reason)
	}
}

// Discover columns from the installed schema, including extension tables and
// non-FK fields such as source_session_id, origin_session_id and image_session_id.
func assertAppRemoved(t *testing.T, s *sqlite.Store, id string) {
	t.Helper()
	ctx := t.Context()
	rows, err := s.Pool.QueryContext(ctx, `SELECT m.name,p.name FROM sqlite_schema m, pragma_table_info(m.name) p
		WHERE m.type='view' AND m.name GLOB 'active_*' AND p.name IN ('session_id','app_id') AND m.name<>'active_idea_executions'`)
	sqltest.Require(t, err)
	columns, err := common.CollectRows(rows, func(row common.Scanner) ([2]string, error) {
		var pair [2]string
		err := row.Scan(&pair[0], &pair[1])
		return pair, err
	})
	sqltest.Require(t, err)
	for _, pair := range columns {
		table, column := pair[0], pair[1]
		var count int
		query := fmt.Sprintf(`SELECT count(*) FROM "%s" WHERE "%s"=?1`, table, column)
		sqltest.Require(t, s.Pool.QueryRowContext(ctx, query, id).Scan(&count))
		want := 0
		if count != want {
			t.Errorf("%s.%s has %d references after deletion, want %d", table, column, count, want)
		}
	}
	var events, broken int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM session_inventory_events WHERE session_id=?1 AND kind='app' AND operation='deleted'`, id).Scan(&events))
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&broken))
	if len(columns) == 0 || events != 1 || broken != 0 {
		t.Fatalf("columns=%d deleted events=%d foreign key violations=%d", len(columns), events, broken)
	}
	t.Logf("scanned %d session/app columns, one tombstone and one deletion event, no FK violations", len(columns))
}

func TestAppLifecycleHTTP(t *testing.T) {
	for _, kind := range []string{ideas.StaticBuild, ideas.DynamicBuild} {
		t.Run(kind, func(t *testing.T) {
			s, owner, ideaID, input := sqltest.CompletionIdeaFixture(t, kind)
			ctx := t.Context()
			execution, err := s.ExecuteIdea(ctx, ideaID, input)
			sqltest.Require(t, err)
			execution = sqltest.CompleteIdeaBuild(t, s, ctx, execution)
			id := execution.App.ID
			api := server.New(s, server.Config{})
			path := "/api/v1/sessions/" + id
			app := "/api/v1/apps/" + id
			var original appsdata.StaticPage
			var publication dynamicdata.Publication
			switch kind {
			case ideas.StaticBuild:
				original, err = s.StaticPage(ctx, id, "")
				sqltest.Require(t, err)
				_, err = sqltest.PublishHTML(ctx, s, id, "第二版", "下一张 内容")
				sqltest.Require(t, err)
			case ideas.DynamicBuild:
				publication, err = s.DynamicPublication(ctx, id)
				sqltest.Require(t, err)
			}
			_, err = s.Submit(ctx, workdata.Submission{SessionID: id, Kind: "chat", Text: "应用工作"})
			sqltest.Require(t, err)
			work, err := s.Claim(ctx, "app-test", time.Minute)
			sqltest.Require(t, err)
			_, err = s.WriteArtifact(ctx, work, artifactsdata.ArtifactWrite{Key: "write", Signature: common.SHA256Hex([]byte("signature")), Path: "note.md", MediaType: "text/markdown", Content: []byte("笔记")})
			sqltest.Require(t, err)
			var start int64
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT max(revision) FROM session_inventory_events").Scan(&start))
			for _, body := range []string{`{}`, `{"pinned":false}`, `{"archived":true}`, `{"title":"x","archived":null}`, `{"name":"x"}`, `{"title":" "}`, `{"title":"a\u0001b"}`, `{"title":"` + strings.Repeat("字", 121) + `"}`} {
				lifecycleRequest(t, api, "PATCH", path, body, 400)
			}
			_, err = s.Pool.ExecContext(ctx, "UPDATE session_settings SET is_model_title_pending=true WHERE session_id=?1", id)
			sqltest.Require(t, err)
			const patch = `{"title":"  我的    书单  "}`
			w := lifecycleRequest(t, api, "PATCH", path, patch, 200)
			var renamed chatdata.Session
			sqltest.Require(t, json.Unmarshal(w.Body.Bytes(), &renamed))
			list := lifecycleRequest(t, api, "GET", "/api/v1/sessions?kind=app", "", 200)
			var sessions []chatdata.Session
			sqltest.Require(t, json.Unmarshal(list.Body.Bytes(), &sessions))
			if len(sessions) != 1 || !reflect.DeepEqual(renamed, sessions[0]) || renamed.Title != "我的 书单" || renamed.LastMessage == nil {
				t.Fatalf("rename response %s differs from %s", w.Body, list.Body)
			}
			lifecycleRequest(t, api, "PATCH", path, patch, 200)
			var pending bool
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT is_model_title_pending FROM session_settings WHERE session_id=?1", id).Scan(&pending))
			events, err := s.SessionInventoryEvents(ctx, start)
			sqltest.Require(t, err)
			if pending || len(events) != 1 || events[0].Operation != "renamed" || events[0].Kind != chatdata.SessionApp {
				t.Fatalf("pending=%v changes=%+v", pending, events)
			}
			sqltest.VerifySessionEventReplay(t, api, start, id, chatdata.SessionApp, "renamed")
			switch kind {
			case ideas.StaticBuild:
				root := app + "/publication"
				version := root + "/" + original.Publication.Version
				{
					preview := lifecycleRequest(t, api, "GET", version+"/preview", "", 200)
					if !strings.Contains(preview.Body.String(), "<title>我的 书单</title>") {
						t.Fatal("preview shell did not use the latest session title")
					}
				}
				download := lifecycleRequest(t, api, "GET", version+"/resources/index.html", "", 200)
				_, params, err := mime.ParseMediaType(download.Header().Get("Content-Disposition"))
				sqltest.Require(t, err)
				history, err := s.StaticPage(ctx, id, original.Publication.Version)
				sqltest.Require(t, err)
				if params["filename"] != "我的 书单.html" || !bytes.Equal(download.Body.Bytes(), original.Files["index.html"]) || !reflect.DeepEqual(history.Publication, original.Publication) {
					t.Fatal("renaming changed a published version or failed to rename the download")
				}
			case ideas.DynamicBuild:
				current, err := s.DynamicPublication(ctx, id)
				sqltest.Require(t, err)
				if !reflect.DeepEqual(publication, current) {
					t.Fatal("renaming changed the dynamic publication")
				}
			}
			sqltest.Require(t, s.Finish(ctx, work, "完成", ""))
			lifecycleRequest(t, api, "DELETE", path, "", 204)
			lifecycleRequest(t, api, "DELETE", path, "", 204)
			lifecycleRequest(t, api, "PATCH", path, patch, 404)
			lifecycleRequest(t, api, "DELETE", "/api/v1/sessions/never-existed", "", 404)
			sqltest.VerifySessionEventReplay(t, api, events[0].Revision, id, chatdata.SessionApp, "deleted")
			assertAppRemoved(t, s, id)
			var kept bool
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT app_id IS NOT NULL AND app_title=?2 FROM idea_executions
				JOIN idea_completion_receipts USING(execution_id) WHERE execution_id=?1`, execution.ID, execution.App.Title).Scan(&kept))
			if !kept {
				t.Fatal("lost original idea title or completion receipt")
			}
			data, err := json.Marshal(input)
			sqltest.Require(t, err)
			base := "/api/v1/ideas/" + ideaID
			{
				response := lifecycleRequest(t, api, "POST", base+"/execute", string(data), 201)
				var result ideasdata.Execution
				sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), &result))
				if result.ID != execution.ID || result.App.ID != "" || result.App.Title != execution.App.Title || result.Status != ideasdata.Completed {
					t.Fatalf("broken completed execution: %+v", result)
				}
			}
			sqltest.Require(t, s.Write(ctx, func(tx *common.Tx) error {
				packet, err := ideasstore.ProactivePacket(ctx, tx, owner, time.Now())
				if err == nil && (len(packet.IdeaHistory) != 1 || !packet.IdeaHistory[0].Activated) {
					return fmt.Errorf("activation regressed: %+v", packet.IdeaHistory)
				}
				return err
			}))
		})
	}
}

func TestSessionLifecycleConflicts(t *testing.T) {
	s, ctx := sqltest.Database(t)
	api := server.New(s, server.Config{})
	side, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat})
	sqltest.Require(t, err)
	_, err = s.CreateTask(ctx, schedulesdata.Task{SessionID: side.ID, Text: "保留提醒", Due: time.Now().Add(time.Hour)})
	sqltest.Require(t, err)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	lifecycleConflict(t, api, "DELETE", primary.ID, "", "primary_protected", "主聊")
	lifecycleConflict(t, api, "PATCH", primary.ID, `{"title":"新标题"}`, "primary_protected", "主聊")
	_, err = s.Submit(ctx, workdata.Submission{SessionID: side.ID, Text: "请继续"})
	sqltest.Require(t, err)
	lifecycleConflict(t, api, "PATCH", side.ID, `{"archived":true}`, "session_busy", "工作")
	lifecycleConflict(t, api, "PATCH", side.ID+"/pin-position", `{"beforeChatId":"other"}`, "session_dependency", "置顶")
	lifecycleConflict(t, api, "POST", side.ID+"/first-message", `{"requestId":"conflict","text":"新消息"}`, "session_dependency", "标识")

	app, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionApp})
	sqltest.Require(t, err)
	id := app.ID
	exec := func(query string, args ...any) {
		t.Helper()
		_, err := s.Pool.ExecContext(ctx, query, args...)
		sqltest.Require(t, err)
	}
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: id})
	sqltest.Require(t, err)

	exec(`INSERT INTO browser_runs(session_id,browser_run_id,status,controller,title,expires_at) VALUES(?1,'window','ready','user','页面',utc_now())`, id)

	exec(`INSERT INTO feed_posts(post_id,origin,title,body,image_session_id) VALUES('post','generated','帖子','图片',?1)`, id)
	sqltest.Require(t, s.DeleteFeedPost(ctx, "post", feeddata.Mutation{}))
	discussion, err := s.Submit(ctx, workdata.Submission{SessionID: id, Kind: "chat", FeedPostID: "intro-welcome", Text: "讨论动态"})
	sqltest.Require(t, err)
	sqltest.Require(t, s.CancelWork(ctx, discussion.ID))
	var message string
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, `SELECT discussion_message_id FROM feed_events WHERE discussion_session_id=?1`, id).Scan(&message))
	sqltest.Require(t, s.DeleteMessage(ctx, id, message))
	queued, err := s.Submit(ctx, workdata.Submission{SessionID: id, Text: "设置闹钟"})
	sqltest.Require(t, err)
	sqltest.Require(t, s.CancelWork(ctx, queued.ID))
	exec(`INSERT INTO ios_installations(installation_id,token_sha256,alarmkit_authorization) VALUES('phone',lower(hex(zeroblob(32))),'authorized');
		INSERT INTO alarms(alarm_id,installation_id,title,schedule_json) VALUES('alarm','phone','起床','{}')`)
	exec(`INSERT INTO alarm_commands(alarm_id,work_id,session_id,revision,kind,status,expires_at)
		VALUES('alarm',?1,?2,1,'create','scheduled',utc_now())`, queued.ID, id)

	exec(`INSERT INTO session_events(session_id,event_seq) SELECT ?1,event_seq FROM session_events WHERE session_id=?2 LIMIT 1`, primary.ID, id)

	sqltest.Require(t, s.DeleteSession(ctx, id))
	assertAppRemoved(t, s, id)
	var stopped bool
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT status='closed' FROM browser_runs WHERE session_id=?", id).Scan(&stopped))
	if !stopped {
		t.Fatal("window left open")
	}
	sqltest.Require(t, s.DeleteSession(ctx, fork.ID))
}

func TestDeleteDynamicAppSchedulesAndFollowups(t *testing.T) {
	s, ctx := sqltest.Database(t)
	primary, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	api := server.New(s, server.Config{})
	publication := sqltest.PublishDynamicScheduleFixture(t, s, ctx)
	id := publication.AppID
	_, err = s.Submit(ctx, workdata.Submission{SessionID: primary.ID, Text: "编辑并跟进"})
	sqltest.Require(t, err)
	creator, err := s.Claim(ctx, "edit", time.Minute)
	sqltest.Require(t, err)
	title := "待发布的标题"
	child, b, src := sqltest.BeginEdit(t, s, ctx, creator, appsdata.Brief{Kind: "dynamic", AppID: id, Title: title, Request: creator.Text})
	lifecycleRequest(t, api, "PATCH", "/api/v1/sessions/"+id, `{"title":"我的名字"}`, 200)
	b, err = s.PublishAppBuild(ctx, child, b, src, appsdata.StaticPage{})
	sqltest.Require(t, err)
	sqltest.FinishBuild(t, s, ctx, child, b)
	updated, err := s.DynamicPublication(ctx, id)
	sqltest.Require(t, err)
	_, err = s.Submit(ctx, workdata.Submission{SessionID: primary.ID, Text: "跟进"})
	sqltest.Require(t, err)
	creator, err = s.Claim(ctx, "followup", time.Minute)
	sqltest.Require(t, err)
	session, err := transaction.ScanSession(s.Pool.QueryRowContext(ctx, transaction.SessionByID, id))
	sqltest.Require(t, err)
	if session.Title != "我的名字" || updated.Title != title {
		t.Fatal("late publication overwrote user title")
	}
	due := time.Now().Add(time.Hour).UTC()
	followup, err := s.CreateDynamicAppFollowup(ctx, creator, dynamicdata.Followup{AppID: id, Version: updated.Version, Target: dynamicdata.FollowupPrimary, Call: dynamicdata.Call{Name: "total"}}, schedulesdata.Task{ID: "linked", Due: due, Text: "跟进"})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, creator, "已安排", ""))
	ordinary, err := s.CreateTask(ctx, schedulesdata.Task{SessionID: id, Due: due, Text: "普通提醒"})
	sqltest.Require(t, err)
	_, _, err = sqltest.SeedDynamicSchedule(ctx, s, id, dynamicdata.ScheduleInput{ID: "refresh", Version: updated.Version, Action: "add", RunAt: &due, Args: json.RawMessage(`{"amount":1}`)})
	sqltest.Require(t, err)
	claim, err := s.ClaimDynamicAppSchedule(ctx, due.Add(time.Second))
	sqltest.Require(t, err)
	if claim.Schedule.AppID != id {
		t.Fatal("no schedule claim")
	}

	_, err = s.Pool.ExecContext(ctx, `INSERT INTO app_public_search_rules VALUES(?1,'','allow'),(?1,'refresh','deny')`, id)
	sqltest.Require(t, err)
	// Fail after stopping pending work, then verify both task owners and
	// the publication survived before retrying the same DELETE.
	_, err = s.Pool.ExecContext(ctx, `CREATE TRIGGER fail_session_deletion BEFORE UPDATE OF deleted_at ON sessions BEGIN SELECT RAISE(ABORT,'late failure'); END`)
	sqltest.Require(t, err)
	path := "/api/v1/sessions/" + id
	lifecycleRequest(t, api, "DELETE", path, "", 500)
	_, err = s.Pool.ExecContext(ctx, "DROP TRIGGER fail_session_deletion")
	sqltest.Require(t, err)
	_, err = s.Task(ctx, primary.ID, followup.ID)
	sqltest.Require(t, err)
	_, err = s.Task(ctx, id, ordinary.ID)
	sqltest.Require(t, err)
	_, err = s.DynamicPublication(ctx, id)
	sqltest.Require(t, err)
	lifecycleRequest(t, api, "DELETE", path, "", 204)
	assertAppRemoved(t, s, id)
	if _, err = s.Task(ctx, primary.ID, ordinary.ID); err == nil {
		t.Fatal("moved deleted task")
	}
	var jobs int
	sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM jobs WHERE job_id=?1 AND is_enabled", followup.ID).Scan(&jobs))
	if jobs != 0 {
		t.Fatalf("follow-up jobs=%d", jobs)
	}
}

func TestDeleteDynamicAppTaskExpiry(t *testing.T) {
	s, ctx := sqltest.Database(t)
	api := server.New(s, server.Config{})
	for _, retired := range []bool{true, false} {
		publication := sqltest.PublishDynamicTaskFixture(t, ctx, s, sqltest.DynamicTaskFixture)
		id := publication.AppID
		task := sqltest.BeginDynamicTaskFixture(t, ctx, s, publication, "launch")
		sqltest.Require(t, s.CancelWork(ctx, task.TaskID))
		if retired {
			_, err := s.Pool.ExecContext(ctx, `UPDATE app_tasks SET is_retired=true WHERE app_id=?1`, id)
			sqltest.Require(t, err)
		} else {
			_, err := s.Pool.ExecContext(ctx, `UPDATE app_tasks SET expires_at=utc_now() WHERE app_id=?1`, id)
			sqltest.Require(t, err)
		}
		due := time.Now().Add(time.Hour)
		_, _, err := sqltest.SeedDynamicSchedule(ctx, s, id, dynamicdata.ScheduleInput{ID: "idle", Version: publication.Version, Action: "other", RunAt: &due})
		sqltest.Require(t, err)
		lifecycleRequest(t, api, "DELETE", "/api/v1/sessions/"+id, "", 204)
		assertAppRemoved(t, s, id)
	}
}
