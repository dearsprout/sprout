package feed

import "testing"

func TestWireCandidatesAreDetached(t *testing.T) {
	candidates := []string{"fixture"}
	wire := NewWire(candidates)
	candidates[0] = "changed"
	got := wire.Candidates()
	if !wire.Available() || got[0] != "fixture" {
		t.Fatalf("invalid Wire configuration: %v", got)
	}
	got[0] = "changed again"
	if wire.Candidates()[0] != "fixture" {
		t.Fatal("caller mutated stored candidates")
	}
	if NewWire(nil).Available() {
		t.Fatal("empty candidates available")
	}
}
