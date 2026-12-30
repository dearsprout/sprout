package editorial

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dearsprout/sprout/internal/capabilities/web"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

func callReadingTool(t *testing.T, ctx context.Context, b *reading, r *Service, name, args string) string {
	t.Helper()
	for _, op := range b.tools(ctx, r) {
		if op.Schema.Name == name {
			body, err := op.Run(ctx, tool.Call{ToolCall: llm.ToolCall{Name: name, Arguments: args}})
			if err != nil {
				t.Fatal(err)
			}
			return body
		}
	}
	t.Fatal("missing tool", name)
	return ""
}

func TestCorrespondentPageSnapshot(t *testing.T) {
	const address = "https://platform.minimax.io/docs/release-notes/models"
	const final = "https://docs.example.org/news?id=7&utm_source=link"
	const next = "http://press.example.org/article"
	ctx := context.WithValue(t.Context(), RecordsKey{}, WorkRecords(t.Context()))
	ctx = withFeedSeat(ctx, "correspondent", "correspondent")
	plan := feeddata.Plan{Trigger: feeddata.TriggerScheduled}
	b, err := newReading(ctx, "correspondent", plan)
	if err != nil {
		t.Fatal(err)
	}
	var reads []string
	r := &Service{PublicReader: func(_ context.Context, u string) (publicweb.Page, error) {
		reads = append(reads, u)
		doc := publicweb.Page{URL: u, FinalURL: u, Status: "success", RetrievedAt: time.Now()}
		if u == address {
			doc.FinalURL = final
			doc.Links = []publicweb.Link{{Index: 1, URL: next}}
		}
		doc.Paragraphs = []publicweb.Paragraph{{Text: strings.Repeat("line\n", 41) + "needle"}}
		return doc, nil
	}}
	call := func(name, args string) string { return callReadingTool(t, ctx, b, r, name, args) }
	if raw := call("browser.lookup_citation_url", fmt.Sprintf(`{"url_id":%q}`, address)); raw != `{"error":"url_not_observed"}` {
		t.Fatal("unread URL entered citations", raw)
	}
	addURL(&b.state.Material.URLs, address)
	var first web.View
	raw := call("browser.open", fmt.Sprintf(`{"url_id":%q}`, address))
	if json.Unmarshal([]byte(raw), &first) != nil || first.URLID != web.SourceID(address) || first.SnapshotID == "" || first.NextLine == nil || *first.NextLine != 40 {
		t.Fatal(raw)
	}
	b, err = newReading(ctx, "correspondent", plan)
	if err != nil || !slices.Equal(b.state.Material.URLs, []string{address, final, next}) || !slices.Equal(b.state.Material.Opened, []string{final}) ||
		len(b.state.Pages) != 1 || b.state.Pages[0].SnapshotID != first.SnapshotID || len(b.state.Pages[0].Paragraphs) != 0 {
		t.Fatal("page receipt did not survive resume", err)
	}
	if raw = call("browser.find", fmt.Sprintf(`{"url_id":%q,"pattern":"needle"}`, first.URLID)); !strings.Contains(raw, `"index":41`) {
		t.Fatal(raw)
	}
	if raw = call("browser.open", fmt.Sprintf(`{"url_id":%q,"line_start":41}`, first.URLID)); !strings.Contains(raw, `"text":"needle"`) {
		t.Fatal(raw)
	}
	if raw = call("browser.open", fmt.Sprintf(`{"url_id":%q,"line_start":43}`, address)); raw != `{"error":"invalid_line_start"}` {
		t.Fatal(raw)
	}
	if raw = call("browser.lookup_citation_url", fmt.Sprintf(`{"url_id":%q}`, first.URLID)); !strings.Contains(raw, `"url":"https://docs.example.org/news?id=7"`) {
		t.Fatal(raw)
	}
	if raw = call("browser.open", fmt.Sprintf(`{"url_id":%q,"outlink_idx":1}`, first.URLID)); !strings.Contains(raw, next) || !slices.Equal(reads, []string{address, next}) {
		t.Fatal(raw, reads)
	}
}

func TestCorrespondentOpenErrors(t *testing.T) {
	ctx := withFeedSeat(t.Context(), "correspondent", "correspondent")
	const address = "http://news.example.org/story"
	b, err := newReading(ctx, "correspondent", feeddata.Plan{Trigger: feeddata.TriggerScheduled})
	if err != nil {
		t.Fatal(err)
	}
	reads := 0
	var reason string
	r := &Service{PublicReader: func(_ context.Context, u string) (publicweb.Page, error) {
		reads++
		if u != address {
			t.Fatal("unexpected destination")
		}
		return publicweb.Page{URL: u, Status: "blocked", Reason: reason}, publicweb.ErrBlocked
	}}
	check := func(id, params, code string) {
		t.Helper()
		raw := callReadingTool(t, ctx, b, r, "browser.open", fmt.Sprintf(`{"url_id":%q%s}`, id, params))
		if raw != fmt.Sprintf(`{"error":%q}`, code) {
			t.Fatal(raw, code)
		}
	}
	for _, id := range []string{"uunknown", "localhost", "https://10.1.2.3/", "http://[::1]/", "http://host.local/", "https://user@news.example.org/", "file:///tmp/page", "ftp://news.example.org/"} {
		check(id, "", "invalid_url_id")
	}
	addURL(&b.state.Material.URLs, address)
	check(address, `,"line_start":-1`, "invalid_line_start")
	check(address, `,"max_age_minutes":-1`, "invalid_max_age_minutes")
	check(address, `,"line_start":1`, "snapshot_unavailable")
	check(address, `,"outlink_idx":1`, "snapshot_unavailable")
	if reads != 0 {
		t.Fatal("invalid request reached reader")
	}
	for key, code := range map[string]string{
		"request_screen": "page_outbound_review", "injection_review": "page_injection_review",
		"redirect_destination": "page_ssrf_blocked", "response_bytes": "page_size_limit", "network": "page_network",
	} {
		reason = key
		check(address, "", code)
	}
	if reads != 5 || len(b.state.Failures) != 5 || len(b.state.Pages) != 0 || len(b.state.Material.Opened) != 0 || len(b.state.Material.URLs) != 1 {
		t.Fatal("failed reads must not create snapshots or opened sources", reads, b.state)
	}
}

func TestOpenRequiresObservedURL(t *testing.T) {
	const address = "https://publisher.example/announcement"
	r := &Service{PublicReader: func(context.Context, string) (publicweb.Page, error) {
		t.Fatal("unobserved URL reached reader")
		return publicweb.Page{}, nil
	}}
	for _, role := range []string{"correspondent", "reporter", "bureau", "wire_desk"} {
		ctx := withFeedSeat(t.Context(), role, role)
		b, err := newReading(ctx, role, feeddata.Plan{})
		if err != nil {
			t.Fatal(err)
		}
		if raw := callReadingTool(t, ctx, b, r, "browser.open", `{"url_id":"`+address+`"}`); raw != `{"error":"invalid_url_id"}` {
			t.Fatal(role, raw)
		}
	}
}
