package editorial

import (
	"strings"
	"unicode/utf8"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/text"
)

// Style measurements describe the rendered copy. Only the model decides
// whether to edit it. Keep Markdown storage size separate from reading length.
type styleAudit struct {
	TitleChars  int  `json:"title_chars"`
	TitleColon  bool `json:"title_colon"`
	BodyChars   int  `json:"body_chars"`
	BodyMDChars int  `json:"body_md_chars"`
	Paragraphs  int  `json:"paragraphs"`
	List        bool `json:"list"`
	Bold        bool `json:"bold"`
	Heading     bool `json:"heading"`
}

func measureStyle(u FeedUnit) styleAudit {
	a := styleAudit{
		TitleChars:  utf8.RuneCountInString(strings.TrimSpace(u.Title)),
		TitleColon:  strings.ContainsAny(u.Title, ":："),
		BodyMDChars: utf8.RuneCountInString(u.Body),
	}
	src := []byte(u.Body)
	doc := goldmark.DefaultParser().Parse(text.NewReader(src))
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if entering {
			switch n := node.(type) {
			case *ast.Paragraph, *ast.TextBlock:
				a.Paragraphs++
			case *ast.List:
				a.List = true
			case *ast.Heading:
				a.Heading = true
			case *ast.Emphasis:
				a.Bold = a.Bold || n.Level == 2
			case *ast.Text:
				a.BodyChars += utf8.RuneCount(n.Value(src))
			case *ast.String:
				a.BodyChars += utf8.RuneCount(n.Value)
			case *ast.AutoLink:
				a.BodyChars += utf8.RuneCount(n.Label(src))
			}
		}
		return ast.WalkContinue, nil
	})
	return a
}
