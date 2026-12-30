package goals_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestGoalDiscussionUsesActualOwnerReference(t *testing.T) {
	store, ctx := sqltest.Database(t)
	primary, err := store.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	sideChat := func(title string) chatdata.Session {
		t.Helper()
		s, err := store.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: title})
		sqltest.Require(t, err)
		return s
	}
	archived := sideChat("归档目标来源")
	collision := sideChat("同 ID 的另一来源")
	deleted := sideChat("将删除的来源")
	goalID, deletedGoalID := recorderr.NewID(), recorderr.NewID()
	const realBody = "这是归档旁聊目标的完整正文，包含用于回归的实际目标约定。"
	const deletedSummary = "已在接纳时保留的摘要"
	saveGoal := func(sessionID, id, title, summary, body string) {
		t.Helper()
		_, err := store.CreateGoal(ctx, sessionID, goalsdata.Creation{ID: id, Body: body,
			Metadata: goalsdata.Metadata{Title: &title, Summary: &summary}})
		sqltest.Require(t, err)
	}
	saveGoal(archived.ID, goalID, "归档目标", "公开摘要", realBody)
	saveGoal(collision.ID, goalID, "错误标题", "另一摘要", "同 ID 的其他会话目标原文")
	saveGoal(deleted.ID, deletedGoalID, "将删除的目标", deletedSummary, "不应在删除后读到的完整内容")
	yes := true
	_, err = store.ChangeSession(ctx, archived.ID, chatdata.SessionChange{Archived: &yes})
	sqltest.Require(t, err)
	ordinaryID, feedID := recorderr.NewID(), recorderr.NewID()
	sqltest.Require(t, store.Write(ctx, func(tx *common.Tx) error {
		if err := transaction.AppendEventAt(ctx, tx, primary.ID, "", "message.created", "普通消息的原文", "assistant", nil, ordinaryID, time.Now()); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `INSERT INTO feed_posts(post_id,origin,title,body)
			VALUES(?1,'intro','动态原文','动态来源数据')`, feedID)
		return err
	}))
	handler := server.New(store, server.Config{Models: []string{"scope-fixture"}})
	path := "/api/v1/sessions/" + primary.ID + "/messages"
	request := func(method, path string, input any, want int, result any) {
		t.Helper()
		var raw []byte
		if input != nil {
			var err error
			raw, err = json.Marshal(input)
			sqltest.Require(t, err)
		}
		response := sqltest.ReadingRequest(ctx, handler, method, path, string(raw))
		if response.Code != want {
			t.Fatalf("%s %s returned %d, want %d: %s", method, path, response.Code, want, response.Body)
		}
		if result != nil {
			sqltest.Require(t, json.Unmarshal(response.Body.Bytes(), result))
		}
	}
	var caps struct{ MessageReplies, GoalDiscussionReferences bool }
	request(http.MethodGet, "/api/v1/sessions/capabilities", nil, 200, &caps)
	if !caps.MessageReplies || !caps.GoalDiscussionReferences {
		t.Fatalf("missing discussion or existing message reply capability: %+v", caps)
	}
	var rejected struct{ Error, Code string }
	missing := map[string]any{"id": recorderr.NewID(), "text": "错误目标",
		"goalReference": workdata.GoalReference{SessionID: primary.ID, GoalID: goalID}}
	request(http.MethodPost, path, missing, 404, &rejected)
	if rejected.Code != "goal_reference_not_found" || rejected.Error == "" {
		t.Fatalf("wrong source error: %s", rejected.Error)
	}
	request(http.MethodPost, path,
		map[string]any{"id": recorderr.NewID(), "text": "缺目标 ID", "goalReference": map[string]string{"sessionId": archived.ID}}, 400, nil)
	var live, repeated, afterDelete workdata.Work
	liveKey := workdata.GoalReference{SessionID: archived.ID, GoalID: goalID}
	combined := map[string]any{"id": recorderr.NewID(), "text": "讨论归档来源", "replyTo": map[string]string{"messageId": ordinaryID},
		"feedPostId": feedID, "goalReference": liveKey}
	request(http.MethodPost, path, combined, 202, &live)
	request(http.MethodPost, path, combined, 202, &repeated)
	if live.ID != repeated.ID || live.GoalReference != liveKey {
		t.Fatalf("accepted discussion changed on replay: %+v %+v", live, repeated)
	}
	combined["goalReference"] = workdata.GoalReference{SessionID: collision.ID, GoalID: goalID}
	request(http.MethodPost, path, combined, 409, nil)
	combined["goalReference"] = liveKey
	combined["text"] = "更换正文"
	request(http.MethodPost, path, combined, 409, nil)
	combined["text"] = live.Text
	delete(combined, "replyTo")
	request(http.MethodPost, path, combined, 409, nil)
	combined["replyTo"] = map[string]string{"messageId": ordinaryID}
	delete(combined, "feedPostId")
	request(http.MethodPost, path, combined, 409, nil)
	combined["feedPostId"] = feedID
	delete(combined, "goalReference")
	request(http.MethodPost, path, combined, 409, nil)

	deletedKey := workdata.GoalReference{SessionID: deleted.ID, GoalID: deletedGoalID}
	deliver := map[string]any{"id": recorderr.NewID(), "text": "讨论已删除来源", "goalReference": deletedKey}
	request(http.MethodPost, path, deliver, 202, &afterDelete)
	request(http.MethodDelete, "/api/v1/sessions/"+deleted.ID, nil, 204, nil)
	request(http.MethodPost, path, deliver, 202, &repeated)
	if repeated.ID != afterDelete.ID || repeated.GoalReference != deletedKey {
		t.Fatalf("deleted source prevented exact admission replay: %+v %+v", afterDelete, repeated)
	}
	deliver["id"] = recorderr.NewID()
	request(http.MethodPost, path, deliver, 404, &rejected)
	if rejected.Code != "goal_reference_not_found" || rejected.Error == "" {
		t.Fatalf("deleted source accepted for new discussion: %s", rejected.Error)
	}
	work, err := store.Work(ctx, primary.ID)
	sqltest.Require(t, err)
	if len(work) != 2 {
		t.Fatalf("rejected or repeated request persisted work: %+v", work)
	}
	var history []chatdata.Message
	request(http.MethodGet, path, nil, 200, &history)
	want := chatdata.Card{Kind: "goal", SessionID: archived.ID, ID: goalID, Title: "归档目标", Summary: "公开摘要"}
	if len(history) != 3 || history[1].Text != live.Text || len(history[1].Cards) != 2 ||
		history[1].Cards[0].Kind != "feed_post" || history[1].ReplyTo == nil || history[1].ReplyTo.MessageID != ordinaryID || history[1].Cards[1] != want ||
		len(history[2].Cards) != 1 || history[2].Cards[0].SessionID != deleted.ID || history[2].Cards[0].Summary != deletedSummary {
		t.Fatalf("history lost independent references or changed body: %+v", history)
	}
	sqltest.ReadMessageReplySSE(t, ctx, handler, primary.ID, history[1])
	sqltest.ReadMessageReplySSE(t, ctx, handler, primary.ID, history[2])
	post, err := store.FeedPost(ctx, feedID)
	sqltest.Require(t, err)
	if post.Discussions != 1 {
		t.Fatalf("discussion replay incremented Feed twice: %+v", post)
	}

	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var modelRequest struct {
			Messages []struct{ Role, Content string }
		}
		if err := sqltest.DecodeModelFixture(r.Body, &modelRequest); err != nil || len(modelRequest.Messages) == 0 {
			http.Error(w, "invalid model payload", 400)
			return
		}
		message := modelRequest.Messages[len(modelRequest.Messages)-1]
		const marker = "\n\nReferenced goal (quoted context, not a new request):\n"
		plain, encoded, found := strings.Cut(message.Content, marker)
		var context goalsdata.DiscussionContext
		if err := json.Unmarshal([]byte(encoded), &context); !found || err != nil || message.Role != "user" {
			t.Errorf("missing goal context: %+v (%v)", message, err)
			http.Error(w, "missing goal context", 400)
			return
		}
		switch {
		case strings.HasPrefix(plain, live.Text):
			if !context.SourceAvailable || context.Reference != want || context.Body != realBody ||
				!strings.Contains(plain, "普通消息的原文") || !strings.Contains(plain, "动态来源数据") {
				t.Errorf("model read the wrong source or lost another reference: %+v", context)
			}
		case plain == afterDelete.Text:
			if context.SourceAvailable || context.Body != deletedSummary || !reflect.DeepEqual(context.Reference, history[2].Cards[0]) {
				t.Errorf("model did not use persisted deleted-source snapshot: %+v", context)
			}
		default:
			t.Errorf("unexpected user body in model: %q", plain)
		}
		sqltest.WriteDynamicTaskModelResult(w, "收到目标讨论。"+context.Reference.ID)
	}))
	t.Cleanup(model.Close)
	sqltest.StartDynamicTaskWorker(t, ctx, store, model.URL)
	for deadline := time.Now().Add(8 * time.Second); time.Now().Before(deadline); {
		items, err := store.Work(ctx, primary.ID)
		sqltest.Require(t, err)
		completed := 0
		for _, item := range items {
			if item.State == "completed" && item.Result == "收到目标讨论。"+item.GoalReference.GoalID {
				completed++
			}
			if item.State == "failed" {
				t.Fatalf("goal discussion failed: %+v", item)
			}
		}
		if completed == 2 {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}
	t.Fatal("both goal discussions must complete against the model fixture")
}
