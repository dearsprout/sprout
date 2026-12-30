package voice_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"github.com/dearsprout/sprout/internal/security/approval"
	security "github.com/dearsprout/sprout/internal/security/review"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/dearsprout/sprout/internal/adapters/realtime"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	productvoice "github.com/dearsprout/sprout/internal/features/voice"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

// Both peers use real media sockets. The upstream is scripted and the worker
// simulates completion after checking the one-shot authorization.
func TestSpokenApprovalWire(t *testing.T) {
	for _, protocol := range []string{"openai-realtime", realtime.TokenPlanAudio} {
		t.Run(protocol, func(t *testing.T) {
			s, ctx := sqltest.Database(t)
			ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			room, err := s.EnsurePrimarySession(ctx)
			sqltest.Require(t, err)
			peer := make(chan *websocket.Conn, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				ws, err := websocket.Accept(w, r, nil)
				if err != nil {
					return
				}
				if protocol == realtime.TokenPlanAudio {
					_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"session.created"}`))
				}
				_, raw, err := ws.Read(ctx)
				var initial struct{ Session json.RawMessage }
				if err != nil || json.Unmarshal(raw, &initial) != nil {
					t.Error("initial session")
					return
				}
				_ = ws.Write(ctx, websocket.MessageText, []byte(`{"type":"session.updated","session":`+string(initial.Session)+`}`))
				peer <- ws
			}))
			defer upstream.Close()
			cfg := realtime.RealtimeConfig{URL: "ws" + strings.TrimPrefix(upstream.URL, "http"), Protocol: protocol, Model: "fixture", InputTranscriptionModel: "asr", Network: sqltest.Route(t)}
			if protocol == realtime.TokenPlanAudio {
				cfg.Model, cfg.InputTranscriptionModel = realtime.TokenPlanCallModel, ""
			}
			provider, err := realtime.NewRealtimeProvider(cfg)
			sqltest.Require(t, err)
			manager := realtime.NewManager(ctx, provider, nil, nil)
			s.VoiceActive = manager.Active
			manager.SetSessionBridge(&productvoice.Service{Store: s, Documents: voiceDocuments{}})
			app := httptest.NewServer(server.New(s, server.Config{Voice: manager}))
			defer app.Close()
			start, _, err := manager.Start(ctx, room.ID, contract.StartRequest{})
			sqltest.Require(t, err)
			url := "ws" + strings.TrimPrefix(app.URL, "http") + "/api/v1/sessions/" + room.ID + "/voice/calls/" + start.Call.ID + "/stream"
			client, _, err := websocket.Dial(ctx, url, &websocket.DialOptions{Subprotocols: []string{contract.Protocol, contract.TokenProtocolPrefix + start.MediaToken}})
			sqltest.Require(t, err)
			defer client.CloseNow()
			send := func(ws *websocket.Conn, raw string) {
				t.Helper()
				sqltest.Require(t, ws.Write(ctx, websocket.MessageText, []byte(raw)))
			}
			read := func(ws *websocket.Conn, want string) []byte {
				t.Helper()
				for {
					_, raw, err := ws.Read(ctx)
					if err != nil {
						t.Fatal(want, err)
					}
					if bytes.Contains(raw, []byte(want)) {
						return raw
					}
				}
			}
			read(client, "active")
			ws := <-peer
			defer ws.CloseNow()
			send(ws, `{"type":"input_audio_buffer.committed","item_id":"u"}`)
			send(ws, `{"type":"conversation.item.input_audio_transcription.completed","item_id":"u","transcript":"查一下文件"}`)
			send(ws, `{"type":"response.created","response":{"id":"r"}}`)
			send(ws, `{"type":"response.function_call_arguments.done","response_id":"r","name":"voice__delegate","call_id":"fn","arguments":"{\"task\":\"查一下文件\"}"}`)
			send(ws, `{"type":"response.done","response":{"id":"r","status":"completed"}}`)
			var id string
			for id == "" {
				sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT coalesce(max(work_id),'') FROM voice_tasks").Scan(&id))
				if id == "" {
					time.Sleep(10 * time.Millisecond)
				}
			}
			work := sqltest.ClaimDelegationFixture(t, s, ctx, id)
			act := p.Action{Category: p.Connectors, Origin: "mail", ScopeID: p.SiteID("mail"), Name: "connector.invoke", ConnectorMode: p.Ask, Key: "1:send", Operation: "发给五月，内容是 .env 文件未找到", ExternalWrite: true}
			policy := security.DefaultSecurityConfig().Approval
			policy.Voice.Enabled = true
			var heard p.UserReview
			dispatch := approval.NewConfiguredDispatcher(s, p.ApprovalReviewers{Voice: func(_ context.Context, v p.UserReview) (p.Result, error) { heard = v; return p.Allow, nil }}, policy)
			cp := sqltest.Turn(json.RawMessage(`{"toolInFlight":"send"}`))
			result1, err := dispatch.PrepareDispatch(ctx, work, act, cp)
			out := result1.Result
			if err != nil || out != p.AskUser {
				t.Fatal(out, err)
			}
			var update struct{ Session struct{ Instructions string } }
			sqltest.Require(t, json.Unmarshal(read(ws, "approval_question"), &update))
			spoken := promptdata.Block("voice/spoken-reply")
			instructions := update.Session.Instructions
			if !strings.HasSuffix(instructions, spoken) || strings.Count(instructions, spoken) != 1 {
				t.Fatal("rule missing from notice")
			}
			_, rest, ok := strings.Cut(instructions, "<approval_question>\n")
			raw, _, _ := strings.Cut(rest, "\n</approval_question>")
			var question string
			if !ok || json.Unmarshal([]byte(raw), &question) != nil || !strings.Contains(question, ".env") {
				t.Fatal("missing host question")
			}
			if raw := read(ws, "response.create"); strings.Contains(string(raw), "instructions") {
				t.Fatal("per-response instructions")
			}
			sqltest.Require(t, json.Unmarshal(read(ws, "session.update"), &update))
			if strings.Contains(update.Session.Instructions, "<approval_question>") || !strings.HasSuffix(update.Session.Instructions, spoken) {
				t.Fatal("transient instruction persisted")
			}
			audio := base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{1, 20}, 480))
			send(ws, `{"type":"response.created","response":{"id":"q"}}`)
			send(ws, `{"type":"response.output_audio.delta","response_id":"q","item_id":"a","output_index":0,"content_index":0,"delta":"`+audio+`"}`)
			read(client, "output_audio.delta")

			send(ws, `{"type":"response.output_audio_transcript.done","response_id":"q","transcript":"给五月发没找到文件，可以吗？"}`)
			send(ws, `{"type":"response.function_call_arguments.done","response_id":"q","name":"voice__delegate","call_id":"extra","arguments":"{\"task\":\"查一下文件\"}"}`)
			send(ws, `{"type":"response.done","response":{"id":"q","status":"completed"}}`)
			read(client, "response.done")

			send(client, `{"type":"input_audio_buffer.append","audio":"`+audio+`"}`)
			read(ws, "input_audio_buffer.append")
			send(ws, `{"type":"input_audio_buffer.speech_started","item_id":"yes"}`)
			send(ws, `{"type":"input_audio_buffer.speech_stopped","item_id":"yes"}`)
			send(ws, `{"type":"input_audio_buffer.committed","item_id":"yes"}`)
			send(ws, `{"type":"conversation.item.input_audio_transcription.completed","item_id":"yes","transcript":"同意。"}`)
			read(client, "同意。")
			list, err := s.Approvals(ctx, room.ID, "", 10)
			sqltest.Require(t, err)
			if len(list.Recent) != 0 || len(list.Pending) != 0 {
				t.Fatal("no spoken decision")
			}
			work = sqltest.ClaimDelegationFixture(t, s, ctx, id)
			next, err := dispatch.PrepareDispatch(ctx, work, act, cp)
			if heard.Question != "给五月发没找到文件，可以吗？" || len(heard.Conversation) != 3 || heard.Conversation[2].Text != "同意。" {
				t.Fatal(heard)
			}
			out = next.Result
			if err != nil || out != p.Allow {
				t.Fatal(out, err)
			}
			sqltest.Require(t, s.Finish(ctx, work, "没有找到文件", ""))
			var result struct{ Item struct{ Output string } }
			sqltest.Require(t, json.Unmarshal(read(ws, "function_call_output"), &result))
			var got contract.TaskResult
			sqltest.Require(t, json.Unmarshal([]byte(result.Item.Output), &got))
			if got.WorkID != id || got.Status != "completed" || got.Text != "没有找到文件" || !got.PublishedToChat || got.SpokenReply != spoken {
				t.Fatal("wrong terminal result")
			}
			var tasks int
			sqltest.Require(t, s.Pool.QueryRowContext(ctx, "SELECT count(*) FROM voice_tasks").Scan(&tasks))
			if tasks != 1 {
				t.Fatal("question resubmitted original task", tasks)
			}
			_ = client.CloseNow()
			_ = ws.CloseNow()
			sqltest.Require(t, manager.Wait(ctx))
		})
	}
}
