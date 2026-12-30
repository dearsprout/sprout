package approval

import (
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"

	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"testing"
)

func TestWebsiteDefaultsMatchBoundaries(t *testing.T) {
	rules := []p.WebsiteRule{{ID: "root", Origin: "https://example.com", IncludeSubdomains: true}, {ID: "exact", Origin: "https://news.example.com"}, {ID: "tenant", Origin: "https://project.github.io", IncludeSubdomains: true}, {ID: "idna", Origin: "https://xn--bcher-kva.de"}}
	for _, tc := range []struct{ origin, want string }{
		{"https://example.com", "root"}, {"https://a.example.com", "root"}, {"https://news.example.com", "exact"}, {"https://EXAMPLE.COM:443/", "root"},
		{"https://example.com.evil.org", ""}, {"https://notexample.com", ""}, {"http://example.com", ""}, {"https://example.com:8443", ""}, {"https://user@example.com", ""},
		{"https://other.github.io", ""}, {"https://a.project.github.io", "tenant"}, {"https://bücher.de", "idna"}, {"https://example.com/path", ""},
	} {
		if got := MatchWebsiteDefault(tc.origin, rules); got != tc.want {
			t.Errorf("%s: %q want %q", tc.origin, got, tc.want)
		}
	}
	for _, origin := range []string{"https://com", "https://co.uk", "https://github.io", "https://*.example.com", "http://127.0.0.1", "https://[::1]", "https://example.com:8443", "https://example.com/path"} {
		if err := ValidateWebsiteCatalog(p.WebsiteCatalog{Version: "1", Rules: []p.WebsiteRule{{ID: "x", Origin: origin, IncludeSubdomains: true}}}); err == nil {
			t.Errorf("accepted unsafe catalog %s", origin)
		}
	}
}

func TestWebsiteDefaultsAuthorizationPriority(t *testing.T) {
	for _, tc := range []struct {
		name, rule, mode  string
		sensitive, review bool
		want              p.Result
		modelCalls        int
	}{
		{"preset", "", p.AskNewSites, false, false, p.Allow, 0},
		{"deny", p.Deny, p.AskNewSites, false, false, p.Deny, 0},
		{"ask over window grant", p.Ask, p.AskNewSites, false, false, p.AskUser, 0},
		{"global ask over window grant", "", p.AskAlways, false, false, p.AskUser, 0},
		{"sensitive", "", p.AskNewSites, true, false, p.AskUser, 0},
		{"unclassified action", "", p.AskNewSites, false, true, p.AskUser, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := &dispatchFixture{facts: p.Facts{DefaultRuleID: "preset", SiteRule: tc.rule, WindowGrant: true, Defaults: p.Defaults{Websites: tc.mode}}}
			calls := 0
			d := NewDispatcherWithReviewer(s, func(context.Context, p.WebsiteReview) (p.Result, error) { calls++; return p.AskUser, nil })
			got, err := d.PrepareDispatch(t.Context(), workdata.Work{Submission: workdata.Submission{Kind: "chat"}}, p.Action{Key: "one", Name: "browser.act", Origin: "https://example.com", WindowID: "window", Sensitive: tc.sensitive, ReviewRequired: tc.review}, nil)
			if err != nil || got.Result != tc.want || calls != tc.modelCalls {
				t.Fatal(got, err, calls)
			}
		})
	}
}

func TestWebsitePolicyRevisionInvalidatesModelAllow(t *testing.T) {
	s := &dispatchFixture{facts: p.Facts{PolicyRevision: 1}}
	d := NewDispatcherWithReviewer(s, func(context.Context, p.WebsiteReview) (p.Result, error) {
		// A preset or settings update may leave the site's textual mode unchanged.
		s.facts.PolicyRevision++
		return p.Allow, nil
	})
	v, err := d.PrepareDispatch(t.Context(), workdata.Work{Submission: workdata.Submission{Kind: "chat"}}, p.Action{Key: "one", WindowID: "window", Origin: "https://example.com"}, nil)
	if err != nil || v.Result != p.AskUser {
		t.Fatal("stale model approval accepted", v, err)
	}
}
