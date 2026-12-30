package prompt

import "testing"

func TestCapabilityPromptFiltersUnavailableTools(t *testing.T) {
	text := "before<!-- tools:lookup.search,lookup.open -->public<!-- /tools --><!-- tools:lookup.browse -->viewer<!-- /tools -->after"
	got, err := FilterTools(text, map[string]bool{"lookup.search": true, "lookup.open": true})
	if err != nil || got != "beforepublicafter" {
		t.Fatalf("filter: %q %v", got, err)
	}
	for _, text := range []string{"<!-- /tools -->", "<!-- tools: -->bad<!-- /tools -->", "<!-- tools:a -->missing", "<!-- tools:a --><!-- tools:b --><!-- /tools --><!-- /tools -->"} {
		if _, err := FilterTools(text, nil); err == nil {
			t.Fatalf("malformed marker accepted: %q", text)
		}
	}
}

func TestCapabilityNegationAndConjunction(t *testing.T) {
	text := "<!-- tools:lookup.search -->search<!-- /tools --><!-- tools:!lookup.search,lookup.browse -->viewer<!-- /tools --><!-- tools:!lookup.search,!lookup.browse -->unavailable<!-- /tools -->"
	for _, tc := range []struct {
		tools map[string]bool
		want  string
	}{
		{map[string]bool{"lookup.search": true, "lookup.browse": true}, "search"},
		{map[string]bool{"lookup.browse": true}, "viewer"},
		{nil, "unavailable"},
	} {
		got, err := FilterTools(text, tc.tools)
		if err != nil || got != tc.want {
			t.Fatalf("got %q %v, want %q", got, err, tc.want)
		}
	}
	for _, marker := range []string{"!", "!!lookup.search", "lookup.search,", "! lookup.search"} {
		if _, err := FilterTools("<!-- tools:"+marker+" -->x<!-- /tools -->", nil); err == nil {
			t.Fatal("invalid condition accepted", marker)
		}
	}
}
