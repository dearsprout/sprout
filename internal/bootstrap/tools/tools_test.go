package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	artifactstools "github.com/dearsprout/sprout/internal/features/artifacts/tools"
	"github.com/dearsprout/sprout/internal/features/identity"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/features/work/resources"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type memoryStore struct {
	Store
	files map[string][]workdata.Resource
	tasks []schedulesdata.Task
}

func (s *memoryStore) Resources(_ context.Context, session, kind string) ([]workdata.Resource, error) {
	return s.files[session+":"+kind], nil
}

func (s *memoryStore) SaveResource(_ context.Context, session string, item workdata.Resource) error {
	key := session + ":" + item.Kind
	for i, existing := range s.files[key] {
		if existing.ID == item.ID {
			s.files[key][i] = item
			return nil
		}
	}
	s.files[key] = append(s.files[key], item)
	return nil
}

func (s *memoryStore) WriteArtifact(ctx context.Context, work workdata.Work, in artifactsdata.ArtifactWrite) (artifactsdata.Artifact, error) {
	body := string(in.Content)
	if in.Replace != "" {
		existing, err := resources.ResourceGet[artifactstools.WorkspaceFile](ctx, s, work.SessionID, "file", in.Path)
		if err != nil {
			return artifactsdata.Artifact{}, err
		}
		if strings.Count(existing.Body, in.Replace) != 1 {
			return artifactsdata.Artifact{}, fmt.Errorf("%w: old text must match exactly once", recorderr.ErrInvalid)
		}
		body = strings.Replace(existing.Body, in.Replace, body, 1)
	}
	now := time.Now().UTC()
	raw, err := json.Marshal(struct {
		artifactstools.WorkspaceFile
		ModifiedAt time.Time `json:"modified_at"`
	}{WorkspaceFile: artifactstools.WorkspaceFile{Path: in.Path, Body: body}, ModifiedAt: now})
	if err != nil {
		return artifactsdata.Artifact{}, err
	}
	return artifactsdata.Artifact{Path: in.Path, ModifiedAt: now, Status: artifactsdata.ArtifactReady},
		s.SaveResource(ctx, work.SessionID, workdata.Resource{Kind: "file", ID: in.Path, Data: raw})
}

func (s *memoryStore) Tasks(_ context.Context, session string) ([]schedulesdata.Task, error) {
	var tasks []schedulesdata.Task
	for _, task := range s.tasks {
		if task.SessionID == session {
			tasks = append(tasks, task)
		}
	}
	return tasks, nil
}

func (s *memoryStore) UpdateTask(_ context.Context, task schedulesdata.Task) (schedulesdata.Task, error) {
	for i, current := range s.tasks {
		if task.ID == current.ID && task.SessionID == current.SessionID {
			s.tasks[i] = task
			return task, nil
		}
	}
	return schedulesdata.Task{}, recorderr.ErrNotFound
}

func TestWorkspaceToolsKeepSessionAndPathBoundaries(t *testing.T) {
	store := &memoryStore{files: map[string][]workdata.Resource{}}
	registry := New(store, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "action", SessionID: "one", Kind: "chat"}}
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"path":"notes/record.txt","content":"hello"}`, ID: "c1", Name: "artifact.write"}}
	if result := registry.Execute(t.Context(), work, call); result != `{"path":"notes/record.txt"}` {
		t.Fatal(result)
	}
	var timestamp struct {
		ModifiedAt time.Time `json:"modified_at"`
	}
	if err := json.Unmarshal(store.files["one:file"][0].Data, &timestamp); err != nil || timestamp.ModifiedAt.IsZero() {
		t.Fatalf("missing modification time on write: %v, %+v", err, timestamp)
	}

	call.Name, call.Arguments = "artifact.read", `{"path":"notes/record.txt"}`
	if result := registry.Execute(t.Context(), work, call); result != `{"path":"notes/record.txt","body":"hello"}` {
		t.Fatal(result)
	}
	call.Name, call.Arguments = "artifact.edit", `{"path":"notes/record.txt","old_text":"hello","new_text":"edited"}`
	call.ID = "c2"
	if result := registry.Execute(t.Context(), work, call); result != `{"path":"notes/record.txt"}` {
		t.Fatal(result)
	}
	previous := timestamp.ModifiedAt
	timestamp.ModifiedAt = time.Time{}
	if err := json.Unmarshal(store.files["one:file"][0].Data, &timestamp); err != nil || timestamp.ModifiedAt.Before(previous) {
		t.Fatalf("missing or earlier modification time on edit: %v, %+v", err, timestamp)
	}
	edited := string(store.files["one:file"][0].Data)
	call.ID = "c3"
	call.Arguments = `{"path":"notes/record.txt","old_text":"missing text","new_text":"unexpected"}`
	if result := registry.Execute(t.Context(), work, call); !strings.Contains(result, `"error"`) || string(store.files["one:file"][0].Data) != edited {
		t.Fatalf("failed edit changed the file: %s", result)
	}
	call.Name, call.Arguments = "artifact.read", `{"path":"notes/record.txt"}`
	work.SessionID = "two"
	if result := registry.Execute(t.Context(), work, call); strings.Contains(result, "edited") || !strings.Contains(result, "not found") {
		t.Fatal(result)
	}
	for _, arg := range []string{`{"path":"../notes/record.txt"}`, `{"path":null}`, `{"path":"notes/record.txt","extra":"foo"}`} {
		call.Arguments = arg
		if result := registry.Execute(t.Context(), work, call); !strings.Contains(result, `"error"`) {
			t.Fatalf("invalid input %s yielded %s", arg, result)
		}
	}
}

func TestTaskUpdateRetainsUnspecifiedSchedule(t *testing.T) {
	now := time.Date(2026, 11, 30, 19, 0, 0, 0, time.UTC)
	store := &memoryStore{tasks: []schedulesdata.Task{
		{ID: "one", SessionID: "s", Text: "Buy coffee", Due: now, Cron: "0 9 * * 1", TimeZone: "Asia/Shanghai", State: "scheduled"},
	}}
	registry := New(store, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "action", SessionID: "s", Kind: "chat"}}
	out := registry.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"id":"one","body":"Buy tea","title":"Shopping","summary":"Buy tea today"}`, ID: "a", Name: "cron.update"}})
	task := store.tasks[0]
	if strings.Contains(out, `"error"`) || task.Text != "Buy tea" || task.Cron != "0 9 * * 1" ||
		task.TimeZone != "Asia/Shanghai" || !task.Due.Equal(now) {
		t.Fatalf("unexpected update %s, %+v", out, task)
	}
}

func TestConnectorSearchUsesInstanceCatalog(t *testing.T) {
	catalog, err := connector.New(connector.Registration{
		Definition: connectorcontract.Definition{ID: "calendar", Name: "Calendar", Description: "Events", ManagementKind: connectorcontract.Auth},
		Status: func(context.Context) (connector.Status, error) {
			return connector.Status{Available: true, Accounts: []connectorcontract.LinkedAccount{
				{Account: connectorcontract.Account{ID: "private-id", Name: "private-login"}},
			}}, nil
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	store := &memoryStore{files: map[string][]workdata.Resource{
		"private:connector": {{ID: "private-import"}},
	}}
	registry := New(store, nil, nil, nil, nil, catalog)
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"query":"CAL"}`, Name: "connector.search"}}
	for _, session := range []string{"private", "another"} {
		work := workdata.Work{Submission: workdata.Submission{SessionID: session, Kind: "chat"}}
		if result := registry.Execute(t.Context(), work, call); result != `[{"id":"calendar","name":"Calendar","description":"Events","status":"已连接"}]` {
			t.Fatalf("unexpected catalog for %s: %s", session, result)
		}
	}
	call.Arguments = `{"query":"private-import"}`
	work := workdata.Work{Submission: workdata.Submission{SessionID: "private", Kind: "chat"}}
	if result := registry.Execute(t.Context(), work, call); result != `[]` {
		t.Fatalf("imported session record entered the catalog: %s", result)
	}
}

func TestAssistantIdentityChangeRequiresRootCurrentChoice(t *testing.T) {
	docs := identity.NewDocuments(t.TempDir())
	registry := New(&memoryStore{}, nil, nil, docs, nil, nil)
	call := rttool.Call{ToolCall: llm.ToolCall{Arguments: `{"name":"芽芽","vibe":"直接"}`, ID: "choose", Name: "onboarding.update_identity"}}
	if !registry.HasEffect(call) {
		t.Fatal("identity changes need durable tool intent")
	}
	work := workdata.Work{Submission: workdata.Submission{ID: "w", SessionID: "s", Kind: "chat", Text: "帮我想几个名字"}}
	if result := registry.Execute(t.Context(), work, call); !strings.Contains(result, `"error"`) {
		t.Fatalf("unconfirmed name accepted: %s", result)
	}
	work.Kind, work.Text = "subagent", "给你改名叫芽芽，风格直接"
	for _, spec := range registry.Specs(t.Context(), work) {
		if spec.Name == call.Name {
			t.Fatal("subagent was offered identity mutation")
		}
	}
	if result := registry.Execute(t.Context(), work, call); !strings.Contains(result, `"error"`) {
		t.Fatalf("subagent changed identity: %s", result)
	}
	before, err := docs.Read()
	if err != nil || before.Name != identitydata.DefaultName {
		t.Fatalf("rejected choices changed state: %+v, %v", before, err)
	}

	work.Kind = "chat"
	if result := registry.Execute(t.Context(), work, call); result != `{"name":"芽芽","vibe":"直接"}` {
		t.Fatalf("explicit chat choice did not succeed: %s", result)
	}
	after, err := docs.Read()
	if err != nil || after.Name != "芽芽" || after.Vibe != "直接" {
		t.Fatalf("chosen identity was not persisted: %+v, %v", after, err)
	}
}

func TestTaskDisplayContract(t *testing.T) {
	store := &memoryStore{tasks: []schedulesdata.Task{{ID: "one", SessionID: "s", Title: "old", Summary: "description", Text: "full instruction", Due: time.Now().Add(time.Hour), State: "scheduled"}}}
	registry := New(store, nil, nil, nil, nil, nil)
	work := workdata.Work{Submission: workdata.Submission{ID: "action", SessionID: "s", Kind: "chat"}}
	call := func(name, args string) string {
		return registry.Execute(t.Context(), work, rttool.Call{ToolCall: llm.ToolCall{Arguments: args, ID: "a", Name: name}})
	}
	for args, part := range map[string]string{
		`{"id":"one","body":"new","title":"title"}`:                 "summary",
		`{"id":"one","body":"new","summary":""}`:                    "title",
		`{"id":"one","title":"  "}`:                                 "title",
		`{"id":"one","title":"a\nb"}`:                               "single line",
		`{"id":"one","summary":"a\rb"}`:                             "single line",
		`{"id":"one","title":"` + strings.Repeat("🌱", 41) + `"}`:    "40",
		`{"id":"one","summary":"` + strings.Repeat("字", 121) + `"}`: "120",
	} {
		if out := call("cron.update", args); !strings.Contains(out, part) || !strings.Contains(out, `"error"`) {
			t.Fatalf("%s: %s", args, out)
		}
	}
	for _, args := range []string{`{"body":"x","delay_seconds":60,"summary":""}`, `{"body":"x","delay_seconds":60,"title":"x"}`} {
		if out := call("cron.create", args); !strings.Contains(out, `"error"`) {
			t.Fatal(out)
		}
	}
	title := strings.Repeat("🌱", 40)
	for _, args := range []string{`{"id":"one","title":" ` + title + ` "}`, `{"id":"one","summary":"  "}`} {
		if out := call("cron.update", args); strings.Contains(out, `"error"`) {
			t.Fatal(out)
		}
	}
	if task := store.tasks[0]; task.Title != title || task.Summary != "" || task.Text != "full instruction" {
		t.Fatal(task)
	}
}
