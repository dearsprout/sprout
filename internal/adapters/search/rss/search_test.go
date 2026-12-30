package rss

import (
	"context"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"os"
	"strings"
	"testing"
)

func TestRecordedResponse(t *testing.T) {
	raw, err := os.ReadFile("testdata/response.xml")
	if err != nil {
		t.Fatal(err)
	}
	var request web.Request
	engine := New(web.SourceDef{Params: web.Params{URL: "https://example.org/feed"}}, "test-secret", func(_ context.Context, in web.Request) ([]byte, error) { request = in; return raw, nil })
	q := web.Query{Query: "public topic", LanguageCode: "en", Limit: 3}
	got, err := engine.Search(t.Context(), q)
	if err != nil || len(got) == 0 || got[0].Title == "" || !strings.HasPrefix(got[0].URL, "https://www.bbc.") {
		t.Fatal(got, err)
	}
	if !strings.HasPrefix(request.URL, "https://") || strings.Contains(request.URL+string(request.Body), "test-secret") {
		t.Fatal("invalid request")
	}
	raw, err = os.ReadFile("../arxiv/testdata/response.xml")
	if err != nil {
		t.Fatal(err)
	}
	got, err = engine.Search(t.Context(), q)
	if err != nil || len(got) != 1 || !strings.HasPrefix(got[0].URL, "https://arxiv.org/abs/") {
		t.Fatal(got, err)
	}
	raw = []byte("not an API response")
	if _, err = engine.Search(t.Context(), q); err == nil {
		t.Fatal("malformed response accepted")
	}
}
