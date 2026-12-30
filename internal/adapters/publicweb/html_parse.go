package publicweb

import (
	"bytes"
	"errors"
	"io"
	"net/url"
	"strings"

	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	"golang.org/x/net/html"
)

const maxHTMLTokens = 100000
const maxHTMLElements = 8192
const maxHTMLDepth = 512

func normalized(value string) string { return strings.Join(strings.Fields(value), " ") }

// Tokenization here only bounds parser work. Visibility, nesting, implicit
// closures, duplicate attributes and foreign content are interpreted from the
// HTML5 tree, never from the tokenizer's self-closing flag.
func parseBoundedHTML(entity []byte) (*html.Node, error) {
	if len(entity) > publicwebcontract.MaxResponseBytes {
		return nil, publicwebcontract.ErrLimited
	}
	tokens := html.NewTokenizer(bytes.NewReader(entity))
	tokens.SetMaxBuf(publicwebcontract.MaxResponseBytes)
	elements := 0
	for count := 0; ; count++ {
		if count > maxHTMLTokens {
			return nil, publicwebcontract.ErrLimited
		}
		kind := tokens.Next()
		if kind == html.ErrorToken {
			if !errors.Is(tokens.Err(), io.EOF) {
				return nil, publicwebcontract.ErrUnsupported
			}
			break
		}
		if kind == html.StartTagToken || kind == html.SelfClosingTagToken {
			elements++
			if elements > maxHTMLElements {
				return nil, publicwebcontract.ErrLimited
			}
		}
	}
	// Scripting stays enabled for HTML parsing semantics (e.g. noscript is inert);
	// parsing never executes scripts or fetches resources.
	root, err := html.Parse(bytes.NewReader(entity))
	if err != nil {
		return nil, publicwebcontract.ErrUnsupported
	}
	type entry struct {
		node  *html.Node
		depth int
	}
	pending := []entry{{root, 0}}
	count := 0
	for len(pending) > 0 {
		next := pending[len(pending)-1]
		pending = pending[:len(pending)-1]
		count++
		if next.depth > maxHTMLDepth || count > maxHTMLTokens {
			return nil, publicwebcontract.ErrLimited
		}
		for child := next.node.LastChild; child != nil; child = child.PrevSibling {
			pending = append(pending, entry{child, next.depth + 1})
		}
	}
	return root, nil
}

// HTML retains the first duplicate attribute, not the last. Namespace-qualified
// attributes (such as xlink:href) must not masquerade as ordinary HTML hrefs.
func htmlAttributes(n *html.Node) map[string]string {
	attrs := make(map[string]string, len(n.Attr))
	for _, a := range n.Attr {
		if a.Namespace != "" {
			continue
		}
		key := strings.ToLower(a.Key)
		if _, exists := attrs[key]; !exists {
			attrs[key] = a.Val
		}
	}
	return attrs
}

func hiddenHTML(attrs map[string]string) bool {
	if _, ok := attrs["hidden"]; ok {
		return true
	}
	style := strings.Join(strings.Fields(strings.ToLower(attrs["style"])), "")
	return strings.EqualFold(attrs["aria-hidden"], "true") || strings.Contains(style, "display:none") || strings.Contains(style, "visibility:hidden")
}

// The first active HTML base affects every relative link, even links that occur
// before it or inside a visible sibling of a hidden base element. Templates are
// inert; a base in a foreign namespace is not an HTML base.
func documentBase(root *html.Node, baseURL string) (*url.URL, bool) {
	base, _ := url.Parse(baseURL)
	var visit func(*html.Node) (bool, bool)
	visit = func(n *html.Node) (bool, bool) {
		if n.Type == html.ElementNode && n.Namespace == "" {
			if n.Data == "template" {
				return false, false
			}
			if n.Data == "base" {
				if raw, ok := htmlAttributes(n)["href"]; ok {
					parsed, err := url.Parse(raw)
					if err != nil {
						return true, true
					}
					if base != nil {
						base = base.ResolveReference(parsed)
					} else {
						base = parsed
					}
					return true, false
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if found, invalid := visit(c); found {
				return true, invalid
			}
		}
		return false, false
	}
	_, invalid := visit(root)
	return base, invalid
}
