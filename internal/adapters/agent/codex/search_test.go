package codex

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

func fakeSearchTurn(f frame, emit func(string, object), done func(string, string)) bool {
	var p struct {
		Input        []struct{ Type, Text string }
		Effort       string
		OutputSchema struct {
			Properties struct{ Results struct{ MaxItems int } }
		}
		SandboxPolicy struct {
			Type          string
			NetworkAccess bool
		}
	}
	if json.Unmarshal(f.Params, &p) != nil || len(p.Input) != 1 || p.Input[0].Type != "text" || p.Effort != "low" || p.OutputSchema.Properties.Results.MaxItems != 2 || p.SandboxPolicy.Type != "readOnly" || p.SandboxPolicy.NetworkAccess {
		return false
	}
	var query external.SearchQuery
	if json.Unmarshal([]byte(p.Input[0].Text), &query) != nil || query.Language != "zh" || query.Limit != 2 || query.TimeSensitivity != "recent_3d" {
		return false
	}
	mode := query.Query
	emit("thread/tokenUsage/updated", object{"tokenUsage": object{"total": object{"inputTokens": 42, "outputTokens": 4}}})
	emit("thread/tokenUsage/updated", object{"tokenUsage": object{"total": object{"inputTokens": 73, "outputTokens": 8, "cachedInputTokens": 24, "reasoningOutputTokens": 2}}})
	const real = "https://example.org/story"
	const other = "https://example.org/other"
	search := object{"id": "s", "type": "webSearch", "action": object{"type": "search", "query": other}, "results": nil}
	body := `{"results":[{"title":"story","url":"` + real + `","published_at":"2026-12-26","snippet":"news"},{"title":"other","url":"` + other + `","published_at":"","snippet":"other"}]}`
	switch mode {
	case "results", "results-open", "two-searches":
		search["results"] = []object{{"url": real}}
	case "explicit-empty":
		search["results"] = []object{}
	case "unsafe":
		body = `{"results":[{"title":"one","url":"ftp://example.org/"},{"title":"two","url":"https://user@example.org/"}]}`
	case "openPage", "findInPage", "terms", "no-search":
	case "empty":
		body = `{"results":[]}`
	case "invalid":
		body = "not JSON"
	case "missing":
		body = `{}`
	case "quota":
		done("failed", "usageLimitExceeded")
		return true
	case "tool":
		emit("item/started", object{"item": object{"type": "commandExecution"}})
		time.Sleep(time.Minute)
		return false
	case "hang":
		_ = os.WriteFile(filepath.Join(os.Getenv("CODEX_HOME"), "waiting"), nil, 0600)
		time.Sleep(time.Minute)
		return false
	default:
		return false
	}
	if mode != "no-search" {
		emit("item/completed", object{"item": search})
	}
	switch mode {
	case "openPage", "findInPage":
		// A visited page can be one of the final results or absent from them.
		target := real
		if mode == "findInPage" {
			target = "https://example.org/background"
		}
		emit("item/completed", object{"item": object{"type": "webSearch", "id": "o", "action": object{"type": mode, "url": target}}})
	case "results-open", "no-search":
		emit("item/completed", object{"item": object{"type": "webSearch", "id": "o", "action": object{"type": "openPage", "url": other}}})
	case "two-searches":
		emit("item/completed", object{"item": object{"type": "webSearch", "id": "s2", "action": object{"type": "search"}, "results": []object{{"url": other}}}})
	}
	emit("item/completed", object{"item": object{"type": "agentMessage", "text": body}})
	done("completed", "")
	return true
}

func TestSearchTurn(t *testing.T) {
	d := fake(t)
	for _, tc := range []struct {
		mode    string
		n       int
		failure error
	}{
		{"terms", 2, nil}, {"results", 1, nil}, {"openPage", 2, nil}, {"findInPage", 2, nil},
		{"results-open", 1, nil}, {"two-searches", 2, nil}, {"explicit-empty", 0, nil}, {"unsafe", 0, nil},
		{"empty", 0, nil}, {"invalid", 0, external.SearchInvalid}, {"missing", 0, external.SearchInvalid}, {"no-search", 0, external.SearchInvalid},
		{"quota", 0, external.Quota}, {"tool", 0, external.Interrupted}, {"unsigned", 0, external.NotLoggedIn},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 6*time.Second)
			defer cancel()
			driver := d
			if tc.mode == "unsigned" {
				driver.Home = filepath.Join(t.TempDir(), "unsigned")
			}
			out, err := driver.Search(ctx, searchRequest(tc.mode))
			if !errors.Is(err, tc.failure) || len(out.Results) != tc.n {
				t.Fatal(out, err)
			}
			if tc.n > 0 && (out.Results[0].URL != "https://example.org/story" || out.Results[0].PublishedAt != "2026-12-26") {
				t.Fatal(out.Results)
			}
			if tc.n == 2 && out.Results[1].URL != "https://example.org/other" {
				t.Fatal(out.Results)
			}
			if err == nil {
				modelResults, searches := 2, 1
				if tc.mode == "empty" {
					modelResults = 0
				}
				if tc.mode == "two-searches" {
					searches = 2
				}
				if out.ModelResults != modelResults || out.SearchActions != searches {
					t.Fatal("wrong retrieval counts", out.ModelResults, out.SearchActions)
				}
			}
			if tc.mode != "tool" && tc.mode != "unsigned" && (!out.Submitted || out.Usage.InputTokens != 73 || out.Usage.CachedInputTokens != 24 || out.Usage.OutputTokens != 8 || out.Usage.ReasoningTokens != 2) {
				t.Fatal(out.Usage)
			}
			assertEmptyHome(t, driver)
		})
	}
}

func searchRequest(mode string) external.SearchRequest {
	return external.SearchRequest{Model: "test", System: "system", Query: external.SearchQuery{Query: mode, Language: "zh", Limit: 2, TimeSensitivity: "recent_3d"}}
}

func TestSearchInterruption(t *testing.T) {
	d := fake(t)
	for _, want := range []error{context.Canceled, context.DeadlineExceeded} {
		t.Run(want.Error(), func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
			defer cancel()
			done := make(chan error, 1)
			go func() { _, err := d.Search(ctx, searchRequest("hang")); done <- err }()
			for {
				files, _ := filepath.Glob(filepath.Join(d.Home, "search-*", "*", "waiting"))
				if len(files) == 1 {
					break
				}
				select {
				case err := <-done:
					t.Fatal("not waiting", err)
				case <-time.After(10 * time.Millisecond):
				}
			}
			if want == context.Canceled {
				cancel()
			}
			if err := <-done; !errors.Is(err, want) {
				t.Fatal(err)
			}
			assertEmptyHome(t, d)
		})
	}
}
