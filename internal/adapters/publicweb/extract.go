package publicweb

import (
	"encoding/json"
	"net/url"
	"slices"
	"strings"

	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	"golang.org/x/net/html"
)

type extraction struct {
	truncated           bool
	title               string
	cover               string
	extraImages         []string
	publication         *publicwebcontract.Publication
	publicationConflict bool
	paragraphs          []publicwebcontract.Paragraph
	links               []publicwebcontract.Link
	linksTruncated      bool
	linksOmitted        int
}

func extract(entity []byte, media string, baseURL string) (out extraction, err error) {
	total := 0
	var dateLines []publicwebcontract.Paragraph
	var region publicwebcontract.Region
	appendText := func(value string) {
		if out.truncated {
			return
		}
		value = normalized(value)
		if value == "" {
			return
		}
		if len(value)+total > publicwebcontract.MaxBodyBytes || media == "text/plain" && len(out.paragraphs) >= publicwebcontract.MaxParagraphs {
			// Keep only whole paragraphs. The tree walk must still check
			// access gates and publication metadata beyond the text budget.
			out.truncated = true
			return
		}
		out.paragraphs = append(out.paragraphs, publicwebcontract.Paragraph{Index: len(out.paragraphs) + 1, Text: value, Region: region})
		if region != publicwebcontract.Boilerplate {
			dateLines = append(dateLines, out.paragraphs[len(out.paragraphs)-1])
		}
		total += len(value)
	}
	if media == "text/plain" {
		for _, line := range strings.Split(string(entity), "\n") {
			appendText(line)
		}
		out.publication, out.publicationConflict = publicationDate(publicationMetadata{}, out.paragraphs, -1, "", baseURL)
		return out, nil
	}
	root, err := parseBoundedHTML(entity)
	if err != nil {
		return out, err
	}
	base, invalidBase := documentBase(root, baseURL)
	seenLinks := map[string]bool{}
	finishAnchor := func(raw, text string) {
		text = normalized(text)
		if raw == "" || text == "" {
			return
		}
		target, e := url.Parse(raw)
		if e != nil || !target.IsAbs() && invalidBase {
			out.linksOmitted++
			return
		}
		if base != nil {
			target = base.ResolveReference(target)
		}
		target.Fragment = ""
		resolved := target.String()
		if !publicwebcontract.AllowedURL(resolved) || seenLinks[resolved] {
			out.linksOmitted++
			return
		}
		if len(out.links) >= 64 || len(text) > 512 {
			out.linksOmitted++
			out.linksTruncated = true
			return
		}
		seenLinks[resolved] = true
		out.links = append(out.links, publicwebcontract.Link{Index: len(out.links) + 1, URL: resolved, Text: text, Region: region})
	}
	var buffer strings.Builder
	paragraphStarts := make(map[int]bool)
	flush := func() { appendText(buffer.String()); buffer.Reset() }
	heading, subheading := -1, -1
	var metadata publicationMetadata
	titleSeen := false
	var walk func(*html.Node, bool, *strings.Builder) error
	walk = func(n *html.Node, inHead bool, anchor *strings.Builder) error {
		if n.Type == html.TextNode {
			if !inHead {
				buffer.WriteString(n.Data)
				if anchor != nil {
					anchor.WriteString(n.Data)
				}
			}
			return nil
		}
		if n.Type != html.ElementNode {
			for c := n.FirstChild; c != nil; c = c.NextSibling {
				if e := walk(c, inHead, anchor); e != nil {
					return e
				}
			}
			return nil
		}
		// SVG/MathML text, canvas and embedded fallbacks are not rendered HTML body
		// evidence. No renderer/CSS/layout or script execution is implied here.
		if n.Namespace != "" {
			return nil
		}
		attrs := htmlAttributes(n)
		if n.Data == "template" || n.Data == "noscript" {
			return nil
		}
		if n.Data == "input" && strings.EqualFold(attrs["type"], "password") {
			return publicwebcontract.ErrBlocked
		}
		if n.Data == "form" {
			v := strings.ToLower(attrs["id"] + " " + attrs["class"])
			if strings.Contains(v, "captcha") || strings.Contains(v, "challenge") {
				return publicwebcontract.ErrBlocked
			}
		}
		if _, ok := attrs["data-paywall"]; ok {
			return publicwebcontract.ErrBlocked
		}
		if hiddenHTML(attrs) {
			return nil
		}
		if n.Data == "title" {
			if !titleSeen {
				titleSeen = true
				var title strings.Builder
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.TextNode {
						title.WriteString(c.Data)
					}
				}
				out.title = normalized(title.String())
				if len(out.title) > 1024 {
					return publicwebcontract.ErrLimited
				}
			}
			return nil
		}
		if n.Data == "meta" {
			property, name, item := strings.ToLower(attrs["property"]), strings.ToLower(attrs["name"]), strings.ToLower(attrs["itemprop"])
			if inHead && len(out.extraImages) < 7 && (property == "og:image" || name == "twitter:image") {
				target, err := url.Parse(strings.TrimSpace(attrs["content"]))
				if err == nil && (target.IsAbs() || !invalidBase && base != nil) {
					if base != nil {
						target = base.ResolveReference(target)
					}
					if url := target.String(); publicwebcontract.SafeImageURL(url) {
						if out.cover == "" {
							out.cover = url
						} else if url != out.cover && !slices.Contains(out.extraImages, url) {
							out.extraImages = append(out.extraImages, url)
						}
					}
				}
			}
			metadata.meta(attrs["content"], property, item, name)
		}
		if n.Data == "time" && strings.EqualFold(attrs["itemprop"], "datePublished") {
			metadata.add(attrs["datetime"], "time itemprop=datePublished datetime")
		}
		switch n.Data {
		case "script":
			if strings.EqualFold(strings.TrimSpace(attrs["type"]), "application/ld+json") {
				var data strings.Builder
				for c := n.FirstChild; c != nil; c = c.NextSibling {
					if c.Type == html.TextNode {
						data.WriteString(c.Data)
					}
				}
				var value any
				if json.Unmarshal([]byte(data.String()), &value) == nil {
					if containsPaywallJSON(value) {
						return publicwebcontract.ErrBlocked
					}
					metadata.jsonLD(value)
				}
			}
			return nil
		case "style", "canvas", "iframe", "object":
			return nil
		}
		inHead = inHead || n.Data == "head"
		previous := region
		next := contentRegion(region, n.Data, attrs)
		block := !inHead && (isBlock(n.Data) || next != previous)
		if block {
			if anchor != nil {
				anchor.WriteByte(' ')
			}
			flush()
			region = next
			if region != publicwebcontract.Boilerplate && heading < 0 && n.Data == "h1" {
				heading = len(dateLines)
			} else if region != publicwebcontract.Boilerplate && subheading < 0 && n.Data == "h2" {
				subheading = len(dateLines)
			}
			if n.Data == "p" {
				paragraphStarts[len(out.paragraphs)] = true
			}
		}
		var ownAnchor strings.Builder
		childAnchor := anchor
		if n.Data == "a" && !inHead {
			childAnchor = &ownAnchor
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if e := walk(c, inHead, childAnchor); e != nil {
				return e
			}
		}
		if n.Data == "a" && !inHead {
			finishAnchor(attrs["href"], ownAnchor.String())
		}
		if block {
			if anchor != nil {
				anchor.WriteByte(' ')
			}
			flush()
			region = previous
		}
		return nil
	}
	if err = walk(root, false, nil); err != nil {
		return out, err
	}
	flush()
	if heading < 0 {
		heading = subheading
	}
	out.publication, out.publicationConflict = publicationDate(metadata, dateLines, heading, out.title, baseURL)
	lower := strings.ToLower(out.title)
	for _, gate := range []string{"just a moment", "verify you are human", "security verification", "access denied", "sign in to continue", "log in to continue"} {
		if strings.Contains(lower, gate) {
			return out, publicwebcontract.ErrBlocked
		}
	}
	if len(out.paragraphs) > publicwebcontract.MaxParagraphs {
		packed, truncated := packLayoutLines(out.paragraphs, paragraphStarts)
		out.truncated = out.truncated || truncated
		out.paragraphs = packed
	}
	return out, err
}

// Lists, table cells and layout divs can generate hundreds of tiny lines.
// Preserve every line (including boundaries used by browser.open) and start
// a new paragraph at each explicit <p>. Drop only whole trailing blocks.
func packLayoutLines(lines []publicwebcontract.Paragraph, starts map[int]bool) ([]publicwebcontract.Paragraph, bool) {
	total := 0
	const targetBytes = 1024
	var out []publicwebcontract.Paragraph
	for i := 0; i < len(lines); {
		if len(out) == publicwebcontract.MaxParagraphs {
			return out, true
		}
		var text strings.Builder
		region := lines[i].Region
		text.WriteString(lines[i].Text)
		i++
		for i < len(lines) && lines[i].Region == region && !starts[i] && text.Len()+1+len(lines[i].Text) <= targetBytes {
			text.WriteByte('\n')
			text.WriteString(lines[i].Text)
			i++
		}
		total += text.Len()
		if total > publicwebcontract.MaxBodyBytes {
			return out, true
		}
		out = append(out, publicwebcontract.Paragraph{Index: len(out) + 1, Text: text.String(), Region: region})
	}
	return out, false
}
func isBlock(tag string) bool {
	switch tag {
	case "p", "div", "article", "section", "main", "header", "footer", "nav", "aside", "h1", "h2", "h3", "h4", "h5", "h6", "li", "ul", "ol", "blockquote", "pre", "br", "hr", "tr", "td", "th", "table":
		return true
	}
	return false
}
func containsPaywallJSON(data any) bool {
	var walk func(any) bool
	walk = func(v any) bool {
		switch x := v.(type) {
		case map[string]any:
			for key, item := range x {
				if key == "isAccessibleForFree" {
					if item == false || item == "false" || item == "False" {
						return true
					}
				}
				if walk(item) {
					return true
				}
			}
		case []any:
			for _, item := range x {
				if walk(item) {
					return true
				}
			}
		}
		return false
	}
	return walk(data)
}
