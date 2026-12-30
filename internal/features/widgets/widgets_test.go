package widgets

import (
	"context"
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type capture struct {
	Store
	widget data.Widget
}

func (c *capture) CreateWidget(_ context.Context, _ workdata.Work, w data.Widget, _ string, _ bool) error {
	c.widget = w
	return nil
}

func TestFragmentAndTextLimits(t *testing.T) {
	store := &capture{}
	service := Service{Store: store}
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat", SessionID: "mine"}}
	id := record.NewID()
	create := func(html, summary string) error {
		return service.Create(t.Context(), w, id, html, "摘要", summary, false)
	}
	for _, html := range []string{" ", "\xff", "<body>x</body>", "<!doctype html>", "<FORM>", "<meta http-equiv=refresh>", "<iframe>", "<audio>",
		`<script defer SRC="external.js"></script>`, `<svg><script href="external.js"></script></svg>`, `<input type="FiLe">`, strings.Repeat("a", data.MaxHTML+1)} {
		if !errors.Is(create(html, ""), record.ErrInvalid) {
			t.Fatal("accepted invalid fragment", len(html))
		}
	}
	for _, summary := range []string{"a\nb", strings.Repeat("图", 121)} {
		if !errors.Is(create("<svg/>", summary), record.ErrInvalid) {
			t.Fatal("invalid summary")
		}
	}
	if err := create(strings.Repeat("a", data.MaxHTML), strings.Repeat("图", 120)); err != nil {
		t.Fatal(err)
	}
	if err := create(`<script>let s="<body>"</script><svg/>`, ""); err != nil || store.widget.FallbackText != "摘要" || store.widget.SessionID != "mine" {
		t.Fatal(err, store.widget)
	}
	w.Scheduled = true
	if !errors.Is(create("x", ""), record.ErrInvalid) {
		t.Fatal("scheduled creation")
	}
}

func TestWidgetHTMLPagesPreserveBytes(t *testing.T) {
	raw := "前\r\n\n" + strings.Repeat("雪", 18000) + "\n" + strings.Repeat("x\n", 270) + "末尾"
	first, next := htmlPage(raw, 1, 2)
	if first != "前\r\n\n" || next != 3 {
		t.Fatal(first, next)
	}
	var got strings.Builder
	got.WriteString(first)
	for next > 0 {
		part, after := htmlPage(raw, next, DefaultLines)
		if part == "" || len(part) > pageBytes || !utf8.ValidString(part) || after != 0 && after <= next {
			t.Fatalf("bad page at %d: %d bytes, next %d", next, len(part), after)
		}
		got.WriteString(part)
		next = after
	}
	if got.String() != raw {
		t.Fatal("changed HTML or line breaks")
	}
}
