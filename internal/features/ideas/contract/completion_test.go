package contract

import (
	"errors"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"testing"
)

type markdownReadback struct {
	CompletionReader
	extra int
}

func (markdownReadback) Identity() (string, string, error) { return "page", "app", nil }
func (markdownReadback) Markdown(p Plan) (string, string, string, string, int, error) {
	return p.FilePath, p.FileBody, "a", "text/markdown", len(p.FileBody), nil
}
func (r markdownReadback) Counts() (int, int, int, int, error)            { return 1, 1, r.extra, 0, nil }
func (markdownReadback) Message(id, role, session string) (string, error) { return "done", nil }
func TestCompletionRejectsExtraDeliverables(t *testing.T) {
	p := Plan{SelectedItemIDs: []string{"a"}, Idea: Summary{Title: "page"}, FilePath: "a.md", FileBody: "正文"}
	for _, extra := range []int{0, 1} {
		receipt, err := VerifyCompletion(markdownReadback{extra: extra}, p, ExecuteInput{}, Execution{}, IdeaPublication{})
		if extra == 0 && (err != nil || len(receipt.Checks) != 5) || extra == 1 && !errors.Is(err, recorderr.ErrConflict) {
			t.Fatal(receipt, err)
		}
	}
}
