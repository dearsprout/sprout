package dynamic

import (
	"bytes"
	"encoding/json"
	"os"
	"testing"
	"time"

	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
)

func TestReadingTemplate(t *testing.T) {
	ctx := t.Context()
	read := func(name string) []byte {
		t.Helper()
		b, err := os.ReadFile("../../../../extensions/skills/sprout-app-building/templates/reading/" + name)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	program := string(read("server.js"))
	def, err := Inspect(ctx, program)
	if err != nil {
		t.Fatal(err)
	}
	state := read("state.json")
	write := func(id, name, args string, valid bool) {
		t.Helper()
		out, err := Run(ctx, program, def, dynamicdata.Call{ID: id, Name: name, Args: json.RawMessage(args)}, state, true, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(out.Data, []byte(`"error"`)) == valid || len(out.InvalidatedQueries) != 1 || out.InvalidatedQueries[0] != "reading_log" {
			t.Fatalf("%s: %+v %s", name, out.InvalidatedQueries, out.Data)
		}
		if !valid && !bytes.Equal(bytes.TrimSpace(state), out.State) {
			t.Fatalf("rejected action changed state: %s", out.State)
		}
		state = out.State
	}
	check := func(count, goal, total int, first string) {
		t.Helper()
		out, err := Run(ctx, program, def, dynamicdata.Call{Name: "reading_log"}, state, false, time.Now())
		if err != nil {
			t.Fatal(err)
		}
		var v struct {
			CompletedSessions, GoalSessions, TotalMinutes int
			Records                                       []struct{ ID, Story string }
		}
		if json.Unmarshal(out.Data, &v) != nil || v.CompletedSessions != count || v.GoalSessions != goal || v.TotalMinutes != total || len(v.Records) != count || (count > 0 && v.Records[0].Story != first) {
			t.Fatal(string(out.Data))
		}
	}
	check(0, 8, 0, "")
	write("goal", "set_goal", `{"goalSessions":1}`, true)
	write("over", "set_goal", `{"goalSessions":366}`, false)
	write("date", "add_record", `{"story":"篇名","minutes":12,"date":"2025-02-29"}`, false)
	write("title", "add_record", `{"story":" ","minutes":12,"date":"2024-02-29"}`, false)
	write("time", "add_record", `{"story":"篇名","minutes":1441,"date":"2024-02-29"}`, false)
	write("first", "add_record", `{"story":" 春 ","minutes":12,"date":"2024-02-29"}`, true)
	write("second", "add_record", `{"story":"冬","minutes":1,"date":"2024-01-31"}`, true)
	check(2, 1, 13, "春")
	write("edit", "edit_record", `{"id":"second","version":1,"story":"秋","minutes":30,"date":"2024-09-10"}`, true)
	write("stale", "delete_record", `{"id":"second","version":1}`, false)
	check(2, 1, 42, "秋")
	write("delete", "delete_record", `{"id":"second","version":2}`, true)
	check(1, 1, 12, "春")
}
