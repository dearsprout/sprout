package contract

import (
	"fmt"
	"strings"
	"testing"
)

func TestBoundedPlacementAndPlainText(t *testing.T) {
	var candidates []Candidate
	var text strings.Builder
	for i := 0; i < 6; i++ {
		id := fmt.Sprintf("%032x", i)
		w := Widget{ID: id, SessionID: "chat", FallbackText: fmt.Sprintf("图%d", i)}
		candidates = append(candidates, Candidate{Widget: w, Shown: i == 0})
		text.WriteString(Token(id))
	}
	unknown := Token(strings.Repeat("e", 32))
	rendered, refs := Place(text.String()+Token(candidates[1].ID)+unknown, candidates)
	if len(refs) != 4 || refs[0].ID != candidates[1].ID || refs[3].ID != candidates[4].ID || strings.Contains(rendered, Token(candidates[0].ID)) || !strings.Contains(rendered, "图5") {
		t.Fatal(rendered, refs)
	}
	refs[0].Title, refs[0].Summary = "图1", ""
	if plain := PlainText(rendered, refs); plain != "图1图2图3图4图5"+unknown {
		t.Fatal(plain)
	}
}
