package notifications

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	notificationsdata "github.com/dearsprout/sprout/internal/features/notifications/contract"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/text"
	"github.com/yuin/goldmark/util"
	"golang.org/x/net/html"
)

func buildAlert(row notificationsdata.Delivery, content notificationsdata.Content, assistantName func() string) notificationsdata.Alert {
	if row.TargetKind == "feed" {
		body := fmt.Sprintf("%d 篇", row.NewCount)
		if headline := previewText(content.Headline); headline != "" {
			body = headline + " · " + body
		}
		return notificationsdata.Alert{Title: "今日动态", Body: body}
	}
	title := content.SessionTitle
	if content.Primary {
		title = ""
		if assistantName != nil {
			title = assistantName()
		}
	}
	title = previewText(title)
	if title == "" {
		title = "Sprout"
	}
	if content.Approval {
		return notificationsdata.Alert{Title: title, Body: "有一项操作等你确认"}
	}
	body, image := previewMarkdownText(content.Text)
	if body == "" {
		switch {
		case image || strings.HasPrefix(content.MediaType, "image/"):
			body = "发来一张图片"
		case strings.HasPrefix(content.MediaType, "video/"):
			body = "[视频]"
		case strings.HasPrefix(content.MediaType, "audio/"):
			body = "[音频]"
		case content.MediaType != "":
			body = "发来一个文件"
		case content.ReferenceKind == "app":
			body = "发来一个应用"
		case content.ReferenceKind != "":
			body = "发来一张卡片"
		default:
			body = "有新消息"
		}
	}
	return notificationsdata.Alert{Title: title, Body: body}
}

var (
	previewMarkdown = goldmark.New(goldmark.WithExtensions(extension.GFM))
	placements      = regexp.MustCompile(`\[\[[^\]\n]*\]\]|\x{e200}[^\x{e201}]*\x{e201}`)
	// Also remove bare addresses in prose and inline code, where there is no
	// Markdown link destination to discard.
	addresses = regexp.MustCompile(`(?i)(?:[a-z][a-z0-9+.-]*://|www\.|mailto:|artifact:|sandbox:|/api/|localhost:[0-9]+|(?:[0-9]{1,3}\.){3}[0-9]{1,3}\b)[^\s<>"，。！？；、）]*`)
)

func previewText(input string) string {
	plain, _ := previewMarkdownText(input)
	return plain
}

// Both the title and body are bounded before JSON encoding. Even at six
// escaped bytes per rune there is ample room for routing and encryption.
func previewMarkdownText(input string) (string, bool) {
	if input == "" {
		return "", false
	}
	src := placements.ReplaceAll(stripMarkup(html.UnescapeString(input)), []byte(" "))
	doc := previewMarkdown.Parser().Parse(text.NewReader(src))
	var visible strings.Builder
	var image bool
	_ = ast.Walk(doc, func(node ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering {
			return ast.WalkContinue, nil
		}
		if node.Type() == ast.TypeBlock {
			visible.WriteByte(' ')
		}
		switch n := node.(type) {
		case *ast.Image:
			image = true
			visible.WriteByte(' ')
			return ast.WalkSkipChildren, nil
		case *ast.AutoLink:
			visible.WriteByte(' ')
			return ast.WalkSkipChildren, nil
		case *ast.Text:
			visible.Write(util.UnescapePunctuations(n.Value(src)))
			if n.SoftLineBreak() || n.HardLineBreak() {
				visible.WriteByte(' ')
			}
		case *ast.String:
			visible.Write(n.Value)
		case *ast.CodeBlock, *ast.FencedCodeBlock:
			visible.Write(n.Lines().Value(src))
		}
		return ast.WalkContinue, nil
	})
	plain := strings.Map(func(r rune) rune {
		if unicode.IsSpace(r) {
			return ' '
		}
		if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) && r != '\u200d' {
			return -1
		}
		return r
	}, visible.String())
	plain = strings.Join(strings.Fields(addresses.ReplaceAllString(plain, " ")), " ")
	const limit = 120
	count := 0
	for i := range plain {
		if count == limit {
			return strings.TrimSpace(plain[:i]) + "…", image
		}
		count++
	}
	return plain, image
}

// Filter before parsing Markdown so a private section spanning paragraphs or
// containing Markdown cannot contribute text. An unclosed section stays hidden.
func stripMarkup(input string) []byte {
	if !strings.Contains(input, "<") {
		return []byte(input)
	}
	z := html.NewTokenizer(strings.NewReader(input))
	var out []byte
	var hidden string
	depth := 0
	for {
		switch z.Next() {
		case html.ErrorToken:
			return out
		case html.TextToken:
			if depth == 0 {
				out = append(out, z.Raw()...)
			}
		case html.SelfClosingTagToken:
			if depth == 0 {
				out = append(out, ' ')
			}
		case html.StartTagToken:
			tag := z.Token()
			if depth > 0 {
				if hidden == tag.Data {
					depth++
				}
			} else if strings.HasSuffix(tag.Data, ":") || strings.Contains(tag.Data, "@") {
				// Angle-bracket URLs and email addresses have no closing tag.
				out = append(out, ' ')
			} else if hiddenTag(tag) {
				hidden, depth = tag.Data, 1
			} else if tag.Data == "br" || tag.Data == "p" || tag.Data == "div" {
				out = append(out, ' ')
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			if depth > 0 && string(name) == hidden {
				depth--
			}
		}
	}
}

func hiddenTag(tag html.Token) bool {
	switch tag.Data {
	case "a", "b", "strong", "i", "em", "u", "s", "del", "ins", "span", "div", "p", "small", "mark", "sub", "sup", "code", "pre", "blockquote":
		for _, attr := range tag.Attr {
			switch attr.Key {
			case "hidden", "style":
				return true
			case "aria-hidden":
				if strings.EqualFold(attr.Val, "true") {
					return true
				}
			}
		}
		return false
	case "br", "hr", "img", "input":
		return false
	default:
		return true
	}
}
