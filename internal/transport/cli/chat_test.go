package cli

import (
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/transport/cli/control"

	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/dearsprout/sprout/internal/runtime/job"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestChatReadsConversationReceipts(t *testing.T) {
	for _, terminal := range []string{"completed", "failed", "cancelled", "waiting"} {
		t.Run(terminal, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			var work atomic.Pointer[workdata.Work]
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Header.Get("Authorization") != "" {
					t.Error("local client sent a credential")
				}
				w.Header().Set("Content-Type", "application/json")
				switch r.Method + " " + r.URL.Path {
				case "POST /api/v1/sessions/existing/messages":
					var input workdata.Submission
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.ID == "" || input.Text != "hello Sprout" {
						t.Errorf("invalid submission: %+v (%v)", input, err)
						w.WriteHeader(http.StatusBadRequest)
						return
					}
					item := workdata.Work{Submission: input, Work: job.Work[workdata.Resume]{State: "queued"}}
					work.Store(&item)
					_ = json.NewEncoder(w).Encode(item)
				case "GET /api/v1/sessions/existing/events":
					item := *work.Load()
					if terminal == "waiting" {
						cancel()
					} else {
						w.Header().Set("Content-Type", "text/event-stream")
						message, _ := json.Marshal(chatdata.Event{Seq: 1, WorkID: item.ID, Type: "message.created", Data: json.RawMessage(`{"role":"assistant","text":"answer"}`)})
						done, _ := json.Marshal(chatdata.Event{Seq: 2, WorkID: item.ID, Type: "work." + terminal, Data: json.RawMessage(`{"error":"upstream error"}`)})
						fmt.Fprintf(w, "id: 1\ndata: %s\n\nid: 2\ndata: %s\n\n", message, done)
					}

				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusNotFound)
				}
			}))
			defer api.Close()
			client, err := newLocalClient(api.URL)
			if err != nil {
				t.Fatal(err)
			}
			defer client.http.CloseIdleConnections()
			var out bytes.Buffer
			deadline, stop := context.WithTimeout(ctx, 3*time.Second)
			defer stop()
			err = client.chat(deadline, "existing", "hello Sprout", &out, false, false, "")
			switch terminal {
			case "completed":
				if err != nil || out.String() != "answer\n" {
					t.Fatalf("completed: %q, %v", out.String(), err)
				}
			case "failed":
				if err == nil || !strings.Contains(err.Error(), "upstream error") {
					t.Fatalf("failed: %q, %v", out.String(), err)
				}
			case "cancelled":
				if err == nil || !strings.Contains(err.Error(), "cancelled: answer") {
					t.Fatalf("cancelled: %v", err)
				}
			default:
				if !errors.Is(err, context.Canceled) {
					t.Fatalf("interrupt: %q, %v", out.String(), err)
				}
			}
		})
	}
}

func TestChatStreamPrintsEachAssistantMessageOnce(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range []chatdata.Event{
			{Seq: 1, WorkID: "reply", Type: "message.created", Data: json.RawMessage(`{"role":"user","text":"question"}`)},
			{Seq: 2, WorkID: "reply", Type: "message.created", Data: json.RawMessage(`{"role":"assistant","text":"checking"}`)},
			{Seq: 3, WorkID: "reply", Type: "message.created", Data: json.RawMessage(`{"role":"assistant","text":"done"}`)},
			{Seq: 4, WorkID: "reply", Type: "work.completed"},
		} {
			body, _ := json.Marshal(event)
			fmt.Fprintf(w, "data: %s\n\n", body)
		}
	}))
	defer api.Close()
	client, err := newLocalClient(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.http.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var out bytes.Buffer
	work := workdata.Work{Submission: workdata.Submission{ID: "reply"}}
	if err := client.awaitReplyOptions(ctx, "session", work, &out, true, false); err != nil || out.String() != "checking\ndone\n" {
		t.Fatalf("stream output=%q err=%v", out.String(), err)
	}
}

func TestChatResumesConversationStreamWithoutDuplicatingReply(t *testing.T) {
	var reads atomic.Int32
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/sessions/session/events" {
			t.Errorf("unexpected path %s", r.URL.Path)
		}
		n := reads.Add(1)
		expected := "0"
		if n > 1 {
			expected = "1"
		}
		if r.Header.Get("Last-Event-ID") != expected {
			t.Errorf("cursor %q, want %q", r.Header.Get("Last-Event-ID"), expected)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, "data: {\"seq\":1,\"workId\":\"reply\",\"type\":\"message.created\",\"data\":{\"role\":\"assistant\",\"text\":\"kept\"}}\n\n")
		if n > 1 {
			fmt.Fprint(w, "data: {\"seq\":2,\"workId\":\"other\",\"type\":\"work.completed\"}\n\ndata: {\"seq\":3,\"workId\":\"reply\",\"type\":\"work.completed\"}\n\n")
		}
	}))
	defer api.Close()
	client, err := newLocalClient(api.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer client.http.CloseIdleConnections()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var out bytes.Buffer
	err = client.awaitReply(ctx, "session", workdata.Work{Submission: workdata.Submission{ID: "reply"}, Work: job.Work[workdata.Resume]{State: "queued"}}, &out)
	if err != nil || out.String() != "kept\n" || reads.Load() != 2 {
		t.Fatalf("out=%q reads=%d err=%v", out.String(), reads.Load(), err)
	}
}

func TestChatSelectsSessionOnlyByFlag(t *testing.T) {
	for _, tc := range []struct {
		session string
		args    []string
	}{
		{"main", []string{"chat", "hello", "Sprout"}},
		{"side", []string{"chat", "--session", "side", "hello", "Sprout"}},
	} {
		t.Run(tc.session, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/sessions/primary":
					if tc.session != "main" {
						t.Error("looked up primary for an explicit session")
					}
					_ = json.NewEncoder(w).Encode(chatdata.Session{ID: "main"})
				case "POST /api/v1/sessions/" + tc.session + "/messages":
					var input workdata.Submission
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil || input.Text != "hello Sprout" {
						t.Errorf("message = %q, error = %v", input.Text, err)
					}
					_ = json.NewEncoder(w).Encode(workdata.Work{Submission: input, Work: job.Work[workdata.Resume]{State: "completed", Result: "ok"}})
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					w.WriteHeader(http.StatusBadRequest)
				}
			}))
			defer api.Close()
			cmd := NewRootCmd(control.Host{
				Load:     func(string, string, map[string]string) (control.Instance, error) { return control.Instance{}, nil },
				Defaults: func(string, string) (control.Defaults, error) { return control.Defaults{}, nil },
				Probe:    func(context.Context, string) (control.Status, error) { return control.Status{URL: api.URL}, nil },
			})
			var out bytes.Buffer
			cmd.SetOut(&out)
			cmd.SetArgs(tc.args)
			if err := cmd.ExecuteContext(t.Context()); err != nil || out.String() != "ok\n" {
				t.Fatalf("chat returned %q, %v", out.String(), err)
			}
		})
	}
}
