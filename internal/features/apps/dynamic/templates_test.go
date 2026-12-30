package dynamic

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode"

	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
)

type templateApp struct {
	t          *testing.T
	program    string
	def        dynamicdata.Definition
	state      json.RawMessage
	view, list string
	now        time.Time
}

func openTemplate(t *testing.T, name, view, list string) *templateApp {
	t.Helper()
	read := func(file string) []byte {
		t.Helper()
		b, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/" + name + "/" + file)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	src := dynamicdata.Source{Title: name, HTML: string(read("index.html")), Program: string(read("server.js")), InitialState: read("state.json")}
	if name == "assistant" {
		src.Capabilities = []dynamicdata.Capability{{Uses: []string{"task"}, Action: "request_digest", ExpectsAction: "save_digest"}}
	}
	_, def, err := InspectSource(t.Context(), src)
	if err != nil {
		t.Fatal(err)
	}
	s := &templateApp{t: t, program: src.Program, def: def, state: json.RawMessage("{}"), view: view, list: list,
		now: time.Date(2026, 3, 1, 8, 0, 0, 0, time.UTC)}
	s.query("{}", 0)
	return s
}

func (s *templateApp) run(id, name, args string) dynamicdata.Result {
	s.t.Helper()
	out, err := Run(s.t.Context(), s.program, s.def, dynamicdata.Call{ID: id, Name: name, Args: json.RawMessage(args)}, s.state, id != "", s.now)
	if err != nil {
		s.t.Fatalf("%s: %v", name, err)
	}
	return out
}

// Every query must return an array, including on a fresh publication.
func (s *templateApp) query(args string, count int) map[string]any {
	s.t.Helper()
	out := s.run("", s.view, args)
	var data map[string]any
	if err := json.Unmarshal(out.Data, &data); err != nil {
		s.t.Fatal(err)
	}
	if rows, ok := data[s.list].([]any); !ok || len(rows) != count {
		s.t.Fatalf("%s: want %d %s, got %.500s", s.view, count, s.list, out.Data)
	}
	return data
}

func (s *templateApp) one(args string) map[string]any {
	s.t.Helper()
	return s.query(args, 1)[s.list].([]any)[0].(map[string]any)
}

func (s *templateApp) save(id, name, args string) {
	s.t.Helper()
	out := s.run(id, name, args)
	var data struct {
		Saved bool
		Error string
	}
	if json.Unmarshal(out.Data, &data) != nil || !data.Saved || data.Error != "" || out.Task != nil || !slices.Equal(out.InvalidatedQueries, []string{s.view}) {
		s.t.Fatalf("%s: %s, invalidated %v, task %v", name, out.Data, out.InvalidatedQueries, out.Task != nil)
	}
	s.state = out.State
}

func (s *templateApp) reject(name, args string) {
	s.t.Helper()
	out := s.run("rejected", name, args)
	var data struct{ Error string }
	if json.Unmarshal(out.Data, &data) != nil || !strings.ContainsFunc(data.Error, func(r rune) bool { return unicode.Is(unicode.Han, r) }) ||
		out.Task != nil || !bytes.Equal(s.state, out.State) {
		s.t.Fatalf("%s: want Chinese error and unchanged state, got %s, task=%v stateChanged=%v", name, out.Data, out.Task != nil, !bytes.Equal(s.state, out.State))
	}
}

// Fill the template's 126 KiB budget without exceeding the host's 128 KiB limit.
// Non-ASCII padding distinguishes a UTF-8 byte limit from a JS string length.
func (s *templateApp) checkFull(name, args string) {
	s.t.Helper()
	const empty = `{"padding":""}`
	prefix := strings.Repeat("满", 1024)
	n := (126 << 10) - len(empty) - len(prefix)
	s.state = json.RawMessage(`{"padding":"` + prefix + strings.Repeat("x", n) + `"}`)
	s.reject(name, args)
}

func TestHabitTemplate(t *testing.T) {
	s := openTemplate(t, "habit", "habits", "habits")
	const add = `{"name":" 阅读 "}`
	s.reject("add_habit", `{"name":" "}`)
	s.save("read", "add_habit", add)
	if row := s.one("{}"); row["id"] != "read" || row["name"] != "阅读" {
		t.Fatal(row)
	}
	s.save("rename", "rename_habit", `{"id":"read","name":"读诗"}`)
	const done = `{"id":"read","day":"2026-03-01","done":true}`
	s.save("first", "set_day", done)
	before := s.state
	s.save("repeat", "set_day", done)
	row := s.one("{}")
	if !bytes.Equal(before, s.state) || row["name"] != "读诗" || !slices.Equal(row["days"].([]any), []any{"2026-03-01"}) {
		t.Fatal(row)
	}
	s.reject("set_day", `{"id":"read","day":"2026-02-29","done":true}`)
	s.reject("set_day", `{"id":"read","day":"2026-03-02","done":true}`)
	s.reject("set_day", `{"id":"read","day":"2026-03-02","done":true,"utcOffsetMinutes":1440}`)
	s.reject("set_day", `{"id":"read","day":"2026-03-01","done":true,"utcOffsetMinutes":-600}`)
	s.save("undo", "set_day", `{"id":"read","day":"2026-03-01","done":false}`)
	if row := s.one("{}"); len(row["days"].([]any)) != 0 {
		t.Fatal(row)
	}
	s.now = s.now.Add(8 * time.Hour)
	s.save("midnight", "set_day", `{"id":"read","day":"2026-03-02","done":true,"utcOffsetMinutes":480}`)
	s.reject("set_day", `{"id":"read","day":"2026-03-03","done":true,"utcOffsetMinutes":480}`)
	s.save("delete", "delete_habit", `{"id":"read"}`)
	s.reject("rename_habit", `{"id":"read","name":"已删除"}`)
	s.query("{}", 0)
	for i := range 15 {
		s.save(fmt.Sprintf("h%d", i), "add_habit", add)
	}
	s.query("{}", 15)
	s.reject("add_habit", add)
}

func TestLedgerTemplate(t *testing.T) {
	s := openTemplate(t, "ledger", "ledger", "entries")
	const feb, mar = `{"month":"2026-02"}`, `{"month":"2026-03"}`
	const add = `{"kind":"out","cents":1,"category":"交通","day":"2026-02-28"}`
	s.reject("add_entry", `{"kind":"in","cents":0.5,"day":"2026-03-01"}`)
	s.reject("add_entry", `{"kind":"out","cents":10,"category":"错误","day":"2026-03-01"}`)
	s.save("fare", "add_entry", add)
	s.save("pay", "add_entry", `{"kind":"in","cents":10,"day":"2026-03-01"}`)
	if row := s.one(feb); row["id"] != "fare" || row["cents"] != 1.0 || row["version"] != 1.0 {
		t.Fatal(row)
	}
	if row := s.one(mar); row["id"] != "pay" || row["category"] != "收入" || row["cents"] != 10.0 {
		t.Fatal(row)
	}
	s.save("budget", "set_budget", `{"cents":105}`)
	s.reject("set_budget", `{"cents":1.5}`)
	s.reject("set_budget", `{"cents":0}`)
	if data := s.query(mar, 1); data["budgetCents"] != 105.0 {
		t.Fatal(data)
	}
	s.save("clear", "set_budget", `{"cents":null}`)
	if budget, ok := s.query(mar, 1)["budgetCents"]; !ok || budget != nil {
		t.Fatalf("budget=%v present=%t", budget, ok)
	}
	const edit = `{"id":"fare","version":1,"kind":"out","cents":29,"category":"交通","day":"2026-02-27"}`
	s.save("edit", "edit_entry", edit)
	s.reject("edit_entry", edit)
	s.reject("delete_entry", `{"id":"fare","version":1}`)
	if row := s.one(feb); row["cents"] != 29.0 || row["version"] != 2.0 || row["day"] != "2026-02-27" {
		t.Fatal(row)
	}
	s.save("delete", "delete_entry", `{"id":"fare","version":2}`)
	s.query(feb, 0)
	s.query(mar, 1)
	s.checkFull("add_entry", add)
}

func TestScoreboardTemplate(t *testing.T) {
	s := openTemplate(t, "scoreboard", "table", "rounds")
	s.reject("set_names", `{"names":["阿明","阿明","",""]}`)
	s.reject("set_names", `{"names":["阿明"]}`)
	s.save("names", "set_names", `{"names":[" 阿明 ","小雨","",""]}`)
	if data := s.query("{}", 0); !slices.Equal(data["names"].([]any), []any{"阿明", "小雨", "", ""}) {
		t.Fatal(data)
	}
	const round = `{"scores":[9,-3,-3,-3]}`
	s.reject("add_round", `{"scores":[9,-3,-3,0]}`)
	s.reject("add_round", `{"scores":[0,0,0,0]}`)
	s.reject("add_round", `{"scores":[1.5,-1.5,0,0]}`)
	s.reject("add_round", `{"scores":[3,-3]}`)
	s.save("first", "add_round", round)
	if row := s.one("{}"); row["id"] != "first" || !slices.Equal(row["scores"].([]any), []any{9.0, -3.0, -3.0, -3.0}) {
		t.Fatal(row)
	}
	s.save("second", "add_round", round)
	s.reject("new_game", `{"lastRoundId":"first"}`)
	s.save("undo", "delete_round", `{"id":"second"}`)
	s.reject("delete_round", `{"id":"second"}`)
	s.save("fresh", "new_game", `{"lastRoundId":"first"}`)
	if data := s.query("{}", 0); data["names"].([]any)[0] != "阿明" {
		t.Fatal(data)
	}
	s.checkFull("add_round", round)
}

func TestMetricTemplate(t *testing.T) {
	s := openTemplate(t, "metric", "metric", "entries")
	s.save("goal", "set_metric", `{"name":"跑步","unit":"公里","goal":10}`)
	if data := s.query("{}", 0); data["goal"] != 10.0 {
		t.Fatal(data)
	}
	s.reject("set_metric", `{"name":"跑步","goal":"10"}`)
	s.save("clear", "set_metric", `{"name":"跑步","unit":"公里","goal":null}`)
	if goal, ok := s.query("{}", 0)["goal"]; !ok || goal != nil {
		t.Fatalf("goal=%v present=%t", goal, ok)
	}
	s.reject("record_value", `{"day":"2026-02-29","value":3}`)
	s.reject("record_value", `{"day":"2026-03-01","value":null}`)
	const add = `{"day":"2026-03-01","value":3.5}`
	s.save("first", "record_value", add)
	if row := s.one("{}"); row["value"] != 3.5 {
		t.Fatal(row)
	}
	s.save("replace", "record_value", `{"day":"2026-03-01","value":0,"note":"休息"}`)
	if row := s.one("{}"); row["day"] != "2026-03-01" || row["value"] != 0.0 || row["note"] != "休息" {
		t.Fatal(row)
	}
	s.save("delete", "delete_value", `{"day":"2026-03-01"}`)
	s.reject("delete_value", `{"day":"2026-03-01"}`)
	s.query("{}", 0)
	s.checkFull("record_value", add)
}

func TestCollectionAndBoardTemplates(t *testing.T) {
	for _, tc := range []struct{ name, record, list, add, edit, invalid string }{
		{"collection", "item", "items",
			`{"title":"春","stage":"want","rating":0}`,
			`{"id":"first","version":1,"title":"春日","stage":"done","rating":5,"creator":"小林","note":"重读"}`,
			`{"title":"春","stage":"want","rating":6}`},
		{"board", "task", "tasks",
			`{"title":"春","stage":"todo"}`,
			`{"id":"first","version":1,"title":"春日","stage":"done","due":"2026-03-01","note":"重读"}`,
			`{"title":"春","stage":"todo","due":"2026-02-29"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTemplate(t, tc.name, tc.name, tc.list)
			add, edit, del := "add_"+tc.record, "edit_"+tc.record, "delete_"+tc.record
			s.reject(add, tc.invalid)
			s.reject(add, `{"title":"春","stage":"unknown","rating":0}`)
			s.save("first", add, tc.add)
			if row := s.one("{}"); row["id"] != "first" || row["title"] != "春" || row["version"] != 1.0 {
				t.Fatal(row)
			}
			s.save("edit", edit, tc.edit)
			s.reject(edit, tc.edit)
			s.reject(del, `{"id":"first","version":1}`)
			row := s.one("{}")
			if row["title"] != "春日" || row["stage"] != "done" || row["note"] != "重读" || row["version"] != 2.0 {
				t.Fatal(row)
			}
			if tc.name == "collection" && (row["rating"] != 5.0 || row["creator"] != "小林") || tc.name == "board" && row["due"] != "2026-03-01" {
				t.Fatal(row)
			}
			s.save("delete", del, `{"id":"first","version":2}`)
			s.query("{}", 0)
			s.checkFull(add, tc.add)
		})
	}
}

func TestFlashcardsTemplate(t *testing.T) {
	s := openTemplate(t, "flashcards", "deck", "cards")
	const add = `{"day":"2026-03-01","front":"一","back":"one"}`
	s.reject("add_card", `{"day":"2026-03-01","front":" ","back":"one"}`)
	s.save("card", "add_card", add)
	s.save("edit", "edit_card", `{"id":"card","front":"二","back":"two"}`)
	if row := s.one("{}"); row["front"] != "二" || row["back"] != "two" || row["reviews"] != 0.0 || row["level"] != 0.0 || row["due"] != "2026-03-01" {
		t.Fatal(row)
	}
	for i, days := range []int{1, 3, 7, 14, 30, 60, 60, 0} {
		args := fmt.Sprintf(`{"id":"card","day":%q,"reviews":%d,"known":%t}`, s.now.Format(time.DateOnly), i, days != 0)
		s.save(fmt.Sprintf("review%d", i), "review_card", args)
		s.reject("review_card", args)
		s.now = s.now.AddDate(0, 0, days)
		level := min(i+1, 6)
		if days == 0 {
			level = 0
		}
		if row := s.one("{}"); row["level"] != float64(level) || row["due"] != s.now.Format(time.DateOnly) || row["reviews"] != float64(i+1) {
			t.Fatalf("after review %d: %v", i+1, row)
		}
	}
	s.save("delete", "delete_card", `{"id":"card"}`)
	s.query("{}", 0)
	s.checkFull("add_card", add)
}

func TestAssistantTemplate(t *testing.T) {
	s := openTemplate(t, "assistant", "journal", "notes")
	if !s.def.AllowsTask("request_digest", "save_digest") || !s.def.IsTaskCallback("save_digest") {
		t.Fatal(s.def.Capabilities)
	}
	s.reject("add_note", `{"text":" "}`)
	s.reject("add_note", `{"text":"`+strings.Repeat("🌱", 501)+`"}`)
	s.save("a", "add_note", `{"text":"出发"}`)
	s.reject("request_digest", "{}")
	s.save("b", "add_note", `{"text":"到达"}`)
	s.reject("save_digest", `{"headline":"行程","points":["出发"],"noteIds":["missing"]}`)
	s.reject("save_digest", `{"headline":"行程","points":["出发"],"noteIds":["a","missing"]}`)
	s.save("digest", "save_digest", `{"headline":"行程","points":["出发"],"noteIds":["a","a"]}`)
	digest := s.query("{}", 2)["digest"].(map[string]any)
	if digest["headline"] != "行程" || !slices.Equal(digest["noteIds"].([]any), []any{"a"}) {
		t.Fatal(digest)
	}
	s.save("update", "save_digest", `{"headline":"抵达","points":["到达"],"noteIds":["b"]}`)
	s.save("delete", "delete_note", `{"id":"a"}`)
	s.reject("delete_note", `{"id":"a"}`)
	s.reject("save_digest", `{"headline":"旧结果","points":["出发"],"noteIds":["a","b"]}`)
	if row := s.one("{}"); row["id"] != "b" || row["text"] != "到达" {
		t.Fatal(row)
	}
	if digest := s.query("{}", 1)["digest"].(map[string]any); digest["headline"] != "抵达" {
		t.Fatal(digest)
	}
	s.checkFull("add_note", `{"text":"新记录"}`)
}

func TestAssistantDigestBudget(t *testing.T) {
	for _, tc := range []struct{ name, text string }{
		{"emoji", "🙂\"\n" + strings.Repeat("🌱", 497)},
		{"escapes", "🙂\"\n" + strings.Repeat("\u0001", 497)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := openTemplate(t, "assistant", "journal", "notes")
			args, err := json.Marshal(map[string]string{"text": tc.text})
			if err != nil {
				t.Fatal(err)
			}
			for i := range 12 {
				s.save(fmt.Sprintf("%0128d", i), "add_note", string(args))
			}
			s.query("{}", 12)
			out := s.run("request", "request_digest", "{}")
			if !bytes.Equal(out.State, s.state) || out.Task == nil || out.Task.ExpectsAction != "save_digest" || string(out.Data) != `{"requested":12}` {
				t.Fatalf("unexpected task response: %s", out.Data)
			}
			task, err := out.Task.Normalize()
			if err != nil || len(out.Task.Message) > 8<<10 {
				t.Fatalf("task message: %d bytes, %v", len(out.Task.Message), err)
			}
			// Ensure truncation preserves all 12 IDs, Unicode and valid JSON.
			var notes []struct{ ID, Text string }
			start := strings.IndexByte(task.Message, '[')
			if start < 0 || json.Unmarshal([]byte(task.Message[start:]), &notes) != nil || len(notes) != 12 {
				t.Fatal("incomplete digest material")
			}
			for i, note := range notes {
				if note.ID != fmt.Sprintf("%0128d", 11-i) || !strings.HasPrefix(note.Text, "🙂\"\n") || !strings.HasPrefix(tc.text, note.Text) {
					t.Fatalf("note %d: %q", i, note)
				}
			}
			t.Logf("task.message = %d bytes", len(task.Message))
		})
	}
}

func TestDynamicPublicTemplates(t *testing.T) {
	for _, name := range []string{"public-brief", "public-watch"} {
		b, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/" + name + "/server.js")
		if err != nil {
			t.Fatal(err)
		}
		src, def, err := InspectSource(t.Context(), dynamicdata.Source{Title: name, Program: string(b), HTML: "<!doctype html><head></head><body></body>", Capabilities: []dynamicdata.Capability{{Action: "refresh_sources", Uses: []string{"search", "fetch", "inference"}}}})
		if err != nil {
			t.Fatal(err)
		}
		state := json.RawMessage("{}")
		for _, mode := range []string{"ready", "failed"} {
			run := dynamicdata.Execution{Invoke: func(ctx context.Context, i int, r dynamicdata.Request) (json.RawMessage, error) {
				if mode == "failed" {
					return json.RawMessage(`{"status":"failed","reason":"请求超时","code":"timeout"}`), nil
				}
				if r.Kind == "inference" {
					return json.RawMessage(`{"status":"ready","data":{"summary":"可核实的摘要"}}`), nil
				}
				return Sample(ctx, i, r)
			}}
			out, err := Evaluate(t.Context(), src.Program, def, dynamicdata.Call{Name: "refresh_sources", ID: mode}, state, true, time.Now(), run)
			if err != nil || !bytes.Contains(out.State, []byte("可核实的摘要")) || !bytes.Contains(out.State, []byte("https://example.org/")) || !bytes.Contains(out.State, []byte(mode)) {
				t.Fatal(name, mode, err, string(out.State))
			}
			state = out.State
		}
	}
}
