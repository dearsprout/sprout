package ideas

import (
	"encoding/json"
	"strings"
	"testing"

	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"
)

func TestIdeaReviewJSONStorageIdentity(t *testing.T) {
	left := json.RawMessage(`{"z": [100.0,-0,1e-3,9007199254740993], "a":{"b":2,"a":"<html> a  b </html>"}}`)
	right := json.RawMessage(`{"a":{"a":"<html> a  b </html>","b":2.000},"z":[1e2,0.00,0.0010,9007199254740993.0]}`)
	a, err := reviewJSON(left)
	if err != nil {
		t.Fatal(err)
	}
	b, err := reviewJSON(right)
	if err != nil {
		t.Fatal(err)
	}
	if string(a) != string(b) {
		t.Fatalf("storage formatting changed identity: %s != %s", a, b)
	}
	changed := json.RawMessage(strings.ReplaceAll(string(right), "9007199254740993", "9007199254740992"))
	if reviewDigest(left) == reviewDigest(changed) {
		t.Fatal("lost exact integer precision")
	}
	changed = json.RawMessage(strings.ReplaceAll(string(right), "a  b", "a b"))
	if reviewDigest(left) == reviewDigest(changed) {
		t.Fatal("authored string bytes changed without invalidating review")
	}
}

func reviewFixture(t *testing.T, p ideasdata.Proposal) ideasdata.Assessment {
	t.Helper()
	c, err := CompileReview(t.Context(), p)
	if err != nil {
		t.Fatal(err)
	}
	a := ideasdata.Assessment{Key: c.Key, Digest: c.Digest, Feasibility: 4, Personalization: 4, Novelty: 4, Value: 4, Craft: 4, Reason: "Synthetic audit of the exact content"}
	for _, target := range c.Items {
		quote := target.Content
		if len(quote) > 1600 {
			quote = quote[:100]
		}
		a.Bindings = append(a.Bindings, ideasdata.ReviewBinding{ItemID: target.ItemID, TargetDigest: target.Digest, Fulfilled: true, Quote: quote})
	}
	return a
}

func TestIdeaReviewBindsActualContentAndRejectsUnsupportedVerdict(t *testing.T) {
	p := preparedFixture()
	a := reviewFixture(t, p)
	p.Review = &a
	if err := CheckReview(t.Context(), p); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name   string
		change func(*ideasdata.Proposal, *ideasdata.Assessment)
	}{
		{"content changed", func(p *ideasdata.Proposal, a *ideasdata.Assessment) { p.Sections[p.Detail.Items[0].ID] += "changed" }},
		{"false quote", func(p *ideasdata.Proposal, a *ideasdata.Assessment) {
			a.Bindings[0].Quote = "promised action not in actual body"
		}},
		{"omitted item", func(p *ideasdata.Proposal, a *ideasdata.Assessment) { a.Bindings = a.Bindings[:1] }},
		{"unsupported external action", func(p *ideasdata.Proposal, a *ideasdata.Assessment) {
			a.Feasibility = 1
			a.Bindings[0].Fulfilled = false
		}},
		{"duplicate outcome", func(p *ideasdata.Proposal, a *ideasdata.Assessment) { a.DuplicateOf = "earlier-card" }},
		{"rating missing", func(p *ideasdata.Proposal, a *ideasdata.Assessment) { a.Value = 0 }},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := preparedFixture()
			a := reviewFixture(t, p)
			test.change(&p, &a)
			p.Review = &a
			if err := CheckReview(t.Context(), p); err == nil {
				t.Fatal("unbound or unsupported assessment accepted")
			}
		})
	}
}

func TestIdeaReviewCompilesAllBuildTypesFromRealOutput(t *testing.T) {
	for _, kind := range []string{StaticBuild, DynamicBuild} {
		t.Run(kind, func(t *testing.T) {
			p := typedFixture(kind)
			c, err := CompileReview(t.Context(), p)
			if err != nil {
				t.Fatal(err)
			}
			if c.Kind != kind || len(c.Items) != len(p.Detail.Items) || c.Boundary == "" {
				t.Fatal("missing actual contract")
			}
			if c.Items[0].Content != p.Build.Materials[c.Items[0].ItemID] {
				t.Fatal("item material not bound")
			}
			a := reviewFixture(t, p)
			p.Review = &a
			if err := CheckReview(t.Context(), p); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestIdeaReviewDigestDoesNotDependOnAssignedCardIdentity(t *testing.T) {
	p := preparedFixture()
	before := ProposalDigest(p)
	p.Detail.ID = "assigned-card"
	if ProposalDigest(p) != before {
		t.Fatal("stored identity invalidated authored content")
	}
	p.Detail.Summary.Summary = "new promise"
	if ProposalDigest(p) == before {
		t.Fatal("promise change did not invalidate assessment")
	}
}

func TestCategoryReviewAndMissingCategory(t *testing.T) {
	p := preparedFixture()
	before := ProposalDigest(p)
	p.Detail.Category = "摄影"
	if before == ProposalDigest(p) {
		t.Fatal("category was not reviewed")
	}
	var detail ideasdata.Detail
	if err := json.Unmarshal([]byte(`{"id":"old","title":"旧卡"}`), &detail); err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{detail.Summary, detail} {
		b, err := json.Marshal(v)
		if err != nil || !strings.Contains(string(b), `"category":""`) {
			t.Fatal(string(b), err)
		}
	}
}
