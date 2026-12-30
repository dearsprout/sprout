package gdelt

import (
	"context"
	"github.com/dearsprout/sprout/internal/capabilities/web"
	"os"
	"strings"
	"testing"
)

func TestRecordedResponse(t *testing.T) {
	raw, err := os.ReadFile("testdata/response.json")
	if err != nil {
		t.Fatal(err)
	}
	var request web.Request
	engine := New(web.SourceDef{Params: web.Params{Timespan: "7d", SourceLang: []string{"eng", "zho"}}}, "test-secret", func(_ context.Context, in web.Request) ([]byte, error) { request = in; return raw, nil })
	q := web.Query{Query: "public topic", LanguageCode: "en", Limit: 3}
	got, err := engine.Search(t.Context(), q)
	if err != nil || len(got) == 0 || got[0].Title == "" || !strings.HasPrefix(got[0].URL, "https://www.archdaily.com/") {
		t.Fatal(got, err)
	}
	if !strings.HasPrefix(request.URL, "https://") || strings.Contains(request.URL+string(request.Body), "test-secret") {
		t.Fatal("invalid request")
	}

	if got[0].PublishedAt != "" || got[0].IndexedAt != "20260717T114500Z" || !strings.Contains(request.URL, "timespan=7d") || !strings.Contains(request.URL, "sourcelang%3Aeng+OR+sourcelang%3Azho") {
		t.Fatal(got, request.URL)
	}
	raw = []byte("not an API response")
	if _, err = engine.Search(t.Context(), q); err == nil {
		t.Fatal("malformed response accepted")
	}
}
