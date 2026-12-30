package chromium

import (
	"bytes"
	"context"
	"fmt"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestSearchControlsUseLiveStructureAndRejectWrites(t *testing.T) {
	executable := os.Getenv("SPROUT_TEST_CHROMIUM")
	if executable == "" {
		t.Skip("set SPROUT_TEST_CHROMIUM")
	}
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
	defer slog.SetDefault(previous)
	const metadata = `<meta name="description" content="A public search engine">`
	cases := []struct {
		name, body string
		want       bool
	}{
		{"textarea GET", `<form role="search"><textarea name="q" aria-label="Query"></textarea><button>Search</button></form>`, true},
		{"unnamed search", `<form><input type="search" aria-label="Query"><button>Search</button></form>`, true},
		{"single unnamed role search", `<form role="search"><textarea aria-label="Query"></textarea><button>Search</button></form>`, true},
		{"script search", metadata + `<section><textarea aria-label="Query"></textarea><button type="submit">Search</button></section>`, true},
		{"POST", `<form role="search" method="post"><textarea name="q" aria-label="Query"></textarea><button>Search</button></form>`, false},
		{"chat editor", `<section><textarea aria-label="Query"></textarea><button type="submit">Send</button></section>`, false},
		{"sensitive control", metadata + `<section><textarea data-sensitive aria-label="Query"></textarea><button>Search</button></section>`, false},
		{"credentials", metadata + `<section><textarea aria-label="Query"></textarea><input type="password"><button>Search</button></section>`, false},
		{"payment", metadata + `<section><textarea aria-label="Query"></textarea><button>Pay</button></section>`, false},
		{"two fields", metadata + `<section><textarea aria-label="Query"></textarea><input><button>Search</button></section>`, false},
	}
	var content atomic.Value
	content.Store("")
	site := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html")
		fmt.Fprint(w, content.Load().(string))
	}))
	defer site.Close()
	l := New(Config{Executable: executable})
	l.testHosts = map[string]string{"search.test:80": strings.TrimPrefix(site.URL, "http://")}
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	browser, err := l.Launch(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer browser.Close()
	e := browser.(*engine)
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			logs.Reset()
			content.Store(tc.body)
			page, err := e.Navigate(ctx, "http://search.test/")
			if err != nil {
				t.Fatal(err)
			}
			for _, el := range page.Elements {
				kind := ""
				if el.Name == "Query" {
					kind = "type"
				} else if el.Role == "button" {
					kind = "click"
				}
				if kind == "" {
					continue
				}
				ordinary, err := ordinaryActionForTest(e, ctx, kind, el.Ref)
				if err != nil || ordinary != tc.want {
					t.Fatalf("%s=%v want %v err=%v", kind, ordinary, tc.want, err)
				}
			}
			if !strings.Contains(logs.String(), "browser action classification") || !strings.Contains(logs.String(), "form_method") {
				t.Fatal("DOM classification was not logged")
			}
			if tc.name == "POST" && !strings.Contains(logs.String(), "non_get_form") {
				t.Fatal("missing form rejection reason")
			}
			if strings.Contains(logs.String(), "A public search engine") {
				t.Fatal("page body leaked")
			}
			if tc.name == "script search" {
				ref := refNamed(t, page, "Query")
				_, err = e.Type(contract.WithOrdinaryInput(ctx), ref, "how to delete an account")
				if err != nil {
					t.Fatal("query text treated as action purpose", err)
				}
			}
		})
	}
}
