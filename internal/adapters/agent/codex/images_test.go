package codex

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
	"github.com/dearsprout/sprout/internal/runtime/llm"
)

func imageFixture() string {
	var b bytes.Buffer
	_ = png.Encode(&b, image.NewGray(image.Rect(0, 0, 32, 24)))
	return base64.StdEncoding.EncodeToString(b.Bytes())
}

func fakeImageTurn(f frame, emit func(string, object), done func(string, string)) bool {
	var p struct {
		Input         []struct{ Type, Text, URL string }
		SandboxPolicy struct {
			Type          string
			NetworkAccess bool
		}
	}
	if json.Unmarshal(f.Params, &p) != nil || p.SandboxPolicy.Type != "readOnly" || p.SandboxPolicy.NetworkAccess || len(p.Input) == 0 {
		return false
	}
	mode := p.Input[len(p.Input)-1].Text
	if mode == "  raw\n描述  " {
		if len(p.Input) != 4 {
			return false
		}
		for i, v := range p.Input[:3] {
			if v.Type != "image" || v.URL != "data:image/png;base64,"+base64.StdEncoding.EncodeToString([]byte{byte(i)}) {
				return false
			}
		}
	} else if len(p.Input) != 1 || p.Input[0].Type != "text" {
		return false
	}
	item := object{"type": "imageGeneration", "id": "image", "status": "completed", "result": imageFixture()}
	home := os.Getenv("CODEX_HOME")
	switch mode {
	case "  raw\n描述  ", "inline":
	case "path", "parallel":
		path := filepath.Join(home, "result.jpg")
		data, _ := base64.StdEncoding.DecodeString(imageFixture())
		if os.WriteFile(path, data, 0600) != nil {
			return false
		}
		if mode == "parallel" {
			// Each process must have a different parent. The test releases them
			// only after all four image files exist simultaneously.
			for {
				if _, err := os.Stat(filepath.Join(home, "release")); err == nil {
					break
				}
				time.Sleep(10 * time.Millisecond)
			}
		}
		delete(item, "result")
		item["savedPath"] = path
	case "file", "missing":
		delete(item, "result")
		item["id"] = mode
		item["fileId"] = "private"
	case "quota":
		item["failure"] = object{"type": "usageLimitExceeded", "limitId": "image", "resetsAt": 2000000000}
		item["status"] = "failed"
	case "error":
		done("failed", "unauthorized")
		return true
	case "empty":
		done("completed", "")
		return true
	case "failed":
		item["status"] = "failed"
	case "duplicate":
		emit("item/completed", object{"item": item})
		item["id"] = "again"
	case "escape":
		item["savedPath"] = filepath.Join(home, "..", "outside")
	case "invalid":
		item["result"] = "not base64"
	case "link":
		path := filepath.Join(home, "image")
		if os.Symlink("model.json", path) != nil {
			return false
		}
		item["savedPath"] = path
	case "tool":
		emit("item/started", object{"item": object{"type": "commandExecution", "id": "cmd"}})
		time.Sleep(time.Minute)
	case "hang":
		_ = os.WriteFile(filepath.Join(home, "waiting"), nil, 0600)
		time.Sleep(time.Minute)
	default:
		return false
	}
	emit("item/started", object{"item": object{"type": "imageGeneration", "id": item["id"], "status": "in_progress"}})
	emit("item/completed", object{"item": item})
	done("completed", "")
	return true
}

func TestImageOnlyNotifications(t *testing.T) {
	for _, name := range []string{"commandExecution", "fileChange", "webSearch", "mcpToolCall", "dynamicToolCall", "collabAgentToolCall", "subAgentActivity", "imageView", "sleep", "unknown"} {
		raw, _ := json.Marshal(object{"item": object{"type": name}})
		if imageTool.permits(frame{Method: "item/completed", Params: raw}) {
			t.Error(name)
		}
	}
	if imageTool.permits(frame{Method: "item/fileChange/outputDelta"}) || imageTool.permits(frame{Method: "item/commandExecution/requestApproval", ID: json.RawMessage("1")}) {
		t.Fatal("allowed native tool traffic")
	}
}

func TestImageTurn(t *testing.T) {
	d := fake(t)
	for _, tc := range []struct {
		mode string
		kind external.Failure
	}{
		{"inline", ""}, {"  raw\n描述  ", ""}, {"path", ""}, {"file", ""},
		{"missing", external.ImageFileUnavailable},
		{"quota", external.Quota},
		{"error", external.NotLoggedIn},
		{"failed", external.Other},
		{"empty", external.ImageMissing},
		{"escape", external.ImageInvalid},
		{"link", external.ImageInvalid},
		{"invalid", external.ImageInvalid},
		{"tool", external.Interrupted},
		{"duplicate", external.Other},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			req := external.ImageRequest{Prompt: tc.mode, MaxBytes: 8 << 20}
			if strings.Contains(tc.mode, "描述") {
				for i := range 3 {
					req.References = append(req.References, llm.Image{MediaType: "image/png", Data: []byte{byte(i)}})
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
			defer cancel()
			b, err := d.GenerateImage(ctx, req)
			if tc.kind == "" {
				cfg, kind, e := image.DecodeConfig(bytes.NewReader(b))
				if err != nil || e != nil || kind != "png" || cfg.Width != 32 || cfg.Height != 24 {
					t.Fatal(err, e, kind, cfg)
				}
			} else {
				var failure external.Failure
				if !errors.As(err, &failure) || failure != tc.kind || len(b) != 0 {
					t.Fatal(err)
				}
				var limit *external.Limit
				if failure == external.Quota && (!errors.As(err, &limit) || limit.QuotaReset().Unix() != 2000000000) {
					t.Fatal(err)
				}
			}
			assertEmptyHome(t, d)
		})
	}
	for _, tc := range []struct {
		name string
		kind external.Failure
	}{{"unsigned", external.NotLoggedIn}, {"unsupported", external.ImageUnsupported}, {"absent", external.NotInstalled}} {
		t.Run(tc.name, func(t *testing.T) {
			runtime := Driver{Path: d.Path, Home: filepath.Join(t.TempDir(), tc.name)}
			if tc.name == "absent" {
				runtime.Path = filepath.Join(t.TempDir(), "missing")
			}
			_, err := runtime.GenerateImage(t.Context(), external.ImageRequest{Prompt: "inline", MaxBytes: 8 << 20})
			if !errors.Is(err, tc.kind) {
				t.Fatal(err)
			}
			assertEmptyHome(t, runtime)
		})
	}
	if _, err := d.GenerateImage(t.Context(), external.ImageRequest{Prompt: "inline", MaxBytes: 8 << 20, References: make([]llm.Image, 4)}); err == nil {
		t.Fatal("accepted 4 references")
	}
}

func assertEmptyHome(t *testing.T, d Driver) {
	t.Helper()
	if files, e := os.ReadDir(d.Home); e != nil || len(files) != 0 {
		t.Fatalf("private data retained: %v %v", files, e)
	}
}

func waitFiles(t *testing.T, d Driver, pattern string, n int) []string {
	t.Helper()
	until := time.Now().Add(10 * time.Second)
	for time.Now().Before(until) {
		paths, _ := filepath.Glob(filepath.Join(d.Home, "image-*", "*", pattern))
		if len(paths) == n {
			return paths
		}
		time.Sleep(15 * time.Millisecond)
	}
	t.Fatal("image processes did not reach barrier")
	return nil
}

func TestConcurrentImageTurns(t *testing.T) {
	d := fake(t)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var g sync.WaitGroup
	for range 4 {
		g.Go(func() {
			b, err := d.GenerateImage(ctx, external.ImageRequest{Prompt: "parallel", MaxBytes: 8 << 20})
			if err != nil || len(b) == 0 {
				t.Error(err)
			}
		})
	}
	for _, f := range waitFiles(t, d, "result.jpg", 4) {
		if err := os.WriteFile(filepath.Join(filepath.Dir(f), "release"), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	g.Wait()
	assertEmptyHome(t, d)
}

func TestImageInterruption(t *testing.T) {
	for _, mode := range []string{"canceled", "timeout"} {
		t.Run(mode, func(t *testing.T) {
			d := fake(t)
			timeout := 10 * time.Second
			if mode == "timeout" {
				timeout = 3 * time.Second
			}
			ctx, cancel := context.WithTimeout(t.Context(), timeout)
			defer cancel()
			done := make(chan error, 1)
			go func() {
				_, err := d.GenerateImage(ctx, external.ImageRequest{Prompt: "hang", MaxBytes: 8 << 20})
				done <- err
			}()
			waitFiles(t, d, "waiting", 1)
			if mode == "canceled" {
				cancel()
			}
			err := <-done
			if !errors.Is(err, ctx.Err()) {
				t.Fatal(err)
			}
			assertEmptyHome(t, d)
		})
	}
}

func TestImageFileBoundary(t *testing.T) {
	home := t.TempDir()
	file := filepath.Join(home, "image")
	if err := os.WriteFile(file, []byte("inside"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(home, "folder")
	if err := os.Symlink(home, link); err != nil {
		t.Fatal(err)
	}
	outside := filepath.Join(t.TempDir(), "image")
	if err := os.WriteFile(outside, []byte("outside"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{filepath.Join(link, "image"), outside, home, "image", home + "/../" + filepath.Base(home) + "/image"} {
		if _, err := readSavedImage(home, name, 8<<20); err == nil {
			t.Fatalf("accepted %s", name)
		}
	}
	if err := os.Truncate(file, 8<<20+1); err != nil {
		t.Fatal(err)
	}
	if _, err := readSavedImage(home, file, 8<<20); err == nil {
		t.Fatal("oversize")
	}
}
