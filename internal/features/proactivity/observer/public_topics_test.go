package observer

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"github.com/dearsprout/sprout/internal/features/proactivity"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	"strings"
	"testing"
	"time"
)

func TestPublicTopicsResumeWithoutRepeatingSummaries(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	cp := ProactiveCheckpoint{Packet: proactivitydata.Packet{UserContext: &proactivitydata.UserContext{Memory: "private-marker"}}}
	queries, reads, summaries, picks := 0, 0, 0, 0
	pick := func(context.Context) ([]string, error) { picks++; return []string{"science", "books", "design"}, nil }
	srv := &Service{Search: web.SearchFunc(func(_ context.Context, q web.Query) (web.Response, error) {
		queries++
		switch q.Query {
		case proactivitydata.PublicQuery("science"):
			return web.Response{Results: []web.Result{{URL: "https://science.example/report"}}}, nil
		case proactivitydata.PublicQuery("books"):
			return web.Response{}, errors.New("fixture failure")
		case proactivitydata.PublicQuery("design"):
			return web.Response{}, nil
		default:
			t.Fatal(q.Query)
			return web.Response{}, nil
		}
	}), Reader: func(_ context.Context, u string) (publicweb.Page, error) {
		reads++
		text := "The sample showed three rings."
		p := publicweb.Page{Version: 1, URL: u, FinalURL: u, Status: "success", RetrievedAt: time.Now().UTC(), Complete: true, MediaType: "text/plain", ResponseBytes: len(text), ResponseDigest: publicweb.Digest([]byte(text)), Paragraphs: []publicweb.Paragraph{{Index: 1, Text: text}}}
		p.Seal()
		return p, nil
	}, Observe: func(ctx context.Context, name string, q observation.Task) (llm.Response, error) {
		summaries++
		if llm.Category(ctx) != "proactivity.public-summary" || name != "proactivity" || !q.Input[0].Quoted || strings.Contains(q.Input[0].Text(), "private-marker") || !strings.Contains(q.Input[0].Text(), "three rings") {
			t.Fatal(q)
		}
		return llm.Response{Message: llm.Assistant(`{"notes":[{"index":0,"summary":"研究样本有三个环。"},{"index":1,"summary":"虚构材料"}]}`)}, nil
	}}
	var raw []byte
	save := func() error {
		raw, _ = json.Marshal(cp)
		if cp.Packet.Research.Topics[0].Status == "success" {
			cancel()
		}
		return nil
	}
	if !errors.Is(srv.researchTopics(ctx, "fixture", &cp, save, pick), context.Canceled) {
		t.Fatal("missing cancellation")
	}
	cp = ProactiveCheckpoint{}
	if err := json.Unmarshal(raw, &cp); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := srv.researchTopics(t.Context(), "fixture", &cp, save, pick); err != nil {
			t.Fatal(err)
		}
	}
	research := cp.Packet.Research
	if queries != 3 || reads != 1 || summaries != 1 || picks != 1 || !research.Valid() || research.Topics[1].Status != "failed" || research.Topics[2].Status != "empty" || len(research.Topics[0].Sources) != 1 {
		t.Fatal(queries, reads, summaries, picks, research)
	}
	s := research.Topics[0].Sources[0]
	if !s.Valid(time.Now()) || s.Valid(s.ExpiresAt) || proactivity.ModelPacket(cp.Packet).Research.Topics[0].Sources[0].Page != nil || s.Page == nil {
		t.Fatal("bad expiry or page projection")
	}
}
