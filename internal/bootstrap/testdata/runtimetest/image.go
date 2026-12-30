package runtimetest

import (
	"bufio"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The real process boundary is exercised without any account or endpoint.
func runImageFixture() {
	type obj = map[string]any
	out := json.NewEncoder(os.Stdout)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(nil, 32<<20)
	_, onboardingErr := os.Stat(os.Args[0] + ".onboarding")
	thread := fmt.Sprintf("thread-%d", os.Getpid())
	for scanner.Scan() {
		var q struct {
			Method string
			ID     int
			Params struct {
				ThreadID string
				Input    []struct{ Text string }
			}
		}
		if json.Unmarshal(scanner.Bytes(), &q) != nil {
			return
		}
		reply := func(v any) { _ = out.Encode(obj{"id": q.ID, "result": v}) }
		switch q.Method {
		case "initialized":
			continue
		case "initialize", "account/rateLimits/read":
			reply(obj{})
		case "account/read":
			reply(obj{"account": obj{"type": "chatgpt"}})
		case "model/list":
			if onboardingErr == nil {
				reply(obj{"data": []obj{{"id": "first"}, {"id": "vision", "isDefault": true, "inputModalities": []string{"image"}}}})
				continue
			}
			reply(obj{"data": []obj{{"id": "vision", "isDefault": true, "inputModalities": []string{"image"}}}})
		case "modelProvider/capabilities/read":
			_, err := os.Stat(os.Args[0] + ".disabled")
			reply(obj{"imageGeneration": os.IsNotExist(err)})
		case "thread/start", "thread/resume":
			if q.Params.ThreadID != "" {
				thread = q.Params.ThreadID
			}
			reply(obj{"thread": obj{"id": thread}, "model": "vision", "approvalPolicy": "never", "sandbox": obj{"type": "readOnly"}})
		case "turn/start":
			reply(obj{"turn": obj{"id": "turn"}})
			if onboardingErr == nil {
				answer := "answer"
				for _, part := range q.Params.Input {
					if strings.Contains(part.Text, "welcome") {
						answer = `{"messages":["hello"]}`
					}
				}
				_ = out.Encode(obj{"method": "item/completed", "params": obj{"threadId": thread, "turnId": "turn", "item": obj{"type": "agentMessage", "id": "message", "text": answer}}})
				_ = out.Encode(obj{"method": "turn/completed", "params": obj{"threadId": thread, "turn": obj{"id": "turn", "status": "completed"}}})
				continue
			}
			var b bytes.Buffer
			_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, 64, 64)))
			item := obj{"type": "imageGeneration", "id": "img", "status": "completed", "result": base64.StdEncoding.EncodeToString(b.Bytes())}
			if q.Params.Input[0].Text == "quota" {
				item["failure"] = obj{"type": "usageLimitExceeded", "limitId": "images", "resetsAt": 2000000000}
			}
			_ = out.Encode(obj{"method": "item/completed", "params": obj{"threadId": thread, "turnId": "turn", "item": item}})
			_ = out.Encode(obj{"method": "turn/completed", "params": obj{"threadId": thread, "turn": obj{"id": "turn", "status": "completed"}}})
		default:
			return
		}
	}
}

func ImageFixture(t *testing.T) string {
	home := t.TempDir()
	t.Setenv("HOME", home)
	path := filepath.Join(home, ".local/bin/codex")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	binary, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(binary, path); err != nil {
		t.Fatal(err)
	}
	return path
}
