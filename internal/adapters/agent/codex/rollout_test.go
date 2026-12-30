package codex

import (
	"crypto/rand"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

// A new process is spawned per open. The only state shared with its successor
// is the synthetic rollout in the test home.
type fixtureRollout struct {
	ID, System string
	Turns      int
}

func (r fixtureRollout) path() string {
	return filepath.Join(os.Getenv("CODEX_HOME"), "sessions", "rollout-test-"+r.ID+".jsonl")
}
func missingThread(out *json.Encoder, f frame) {
	_ = out.Encode(object{"id": f.ID, "error": object{"code": -32600, "message": "no rollout found for thread id"}})
}
func (r *fixtureRollout) open(out *json.Encoder, f frame, model, id, system string) {
	r.ID = id
	if id == "" {
		r.ID = rand.Text()
		_ = os.MkdirAll(filepath.Dir(r.path()), 0700)
	} else {
		b, err := os.ReadFile(r.path())
		if err != nil || json.Unmarshal(b, r) != nil {
			missingThread(out, f)
			return
		}
	}
	r.System = system
	_ = out.Encode(object{"id": f.ID, "result": object{"thread": object{"id": r.ID}, "model": model, "approvalPolicy": "never", "sandbox": object{"type": "readOnly"}}})
}
func (r *fixtureRollout) remove(out *json.Encoder, f frame, id string) {
	r.ID = id
	if _, err := os.Stat(r.path()); err != nil {
		missingThread(out, f)
		return
	}
	if f.Method == "thread/delete" {
		_ = os.Remove(r.path())
	}
	_ = out.Encode(object{"id": f.ID, "result": object{"thread": object{"id": id, "path": r.path()}}})
}
func (r *fixtureRollout) prompt(out *json.Encoder, f frame) {
	var p struct {
		Input             []struct{ Text string }
		AdditionalContext *struct{ Instructions struct{ Kind, Value string } }
	}
	_ = json.Unmarshal(f.Params, &p)
	if strings.Contains(r.System, "dynamic-") || p.AdditionalContext != nil && (p.AdditionalContext.Instructions.Kind != "application" || p.AdditionalContext.Instructions.Value == "") {
		os.Exit(37)
	}
	for _, i := range p.Input {
		if strings.Contains(i.Text, "同名片段以最新一份为准") {
			os.Exit(38)
		}
	}
	if len(p.Input) == 1 && p.Input[0].Text == "interrupt-before-ack" && r.Turns > 0 {
		os.Exit(37)
	}
	r.Turns++
	data, _ := json.Marshal(r)
	_ = os.WriteFile(r.path(), data, 0600)
	_ = out.Encode(object{"id": f.ID, "result": object{"turn": object{"id": "turn"}}})
	emit := func(method string, v object) {
		v["threadId"] = r.ID
		v["turnId"] = "turn"
		_ = out.Encode(object{"method": method, "params": v})
	}
	if r.Turns > 1 && len(p.Input) == 1 && p.Input[0].Text == "overflow" {
		emit("turn/completed", object{"turn": object{"id": "turn", "status": "failed", "error": object{"codexErrorInfo": "contextWindowExceeded"}}})
		return
	}
	if len(p.Input) == 1 && (p.Input[0].Text == "compact" || p.Input[0].Text == "compact-stop") {
		emit("item/started", object{"item": object{"type": "contextCompaction", "id": "compact"}})
		emit("thread/tokenUsage/updated", object{"tokenUsage": object{"total": object{"inputTokens": 100*r.Turns - 30, "cachedInputTokens": 20*r.Turns - 6, "outputTokens": 9*r.Turns - 3}}})
		emit("item/completed", object{"item": object{"type": "contextCompaction", "id": "compact"}})
		if p.Input[0].Text == "compact-stop" {
			emit("turn/completed", object{"turn": object{"id": "turn", "status": "interrupted"}})
			return
		}
	}
	emit("thread/tokenUsage/updated", object{"tokenUsage": object{"total": object{"inputTokens": 100 * r.Turns, "cachedInputTokens": 20 * r.Turns, "outputTokens": 9 * r.Turns}}})
	emit("item/completed", object{"item": object{"type": "agentMessage", "id": "m", "text": "answer"}})
	emit("turn/completed", object{"turn": object{"id": "turn", "status": "completed"}})
}
