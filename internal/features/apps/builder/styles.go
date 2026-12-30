package builder

import (
	"context"
	"regexp"
	"slices"
	"strings"

	appsdata "github.com/dearsprout/sprout/internal/features/apps/contract"
	"golang.org/x/image/colornames"
	"golang.org/x/net/html"
)

type pageStyle struct {
	Title string `json:"title,omitempty"`
	Seed  string `json:"seed,omitempty"`
	Paper string `json:"paper,omitempty"`
	Font  string `json:"font,omitempty"`
}

func (x *run) addStyleContext(ctx context.Context, input map[string]any) error {
	if x.build.StylePreferences != "" {
		input["style_preferences"] = x.build.StylePreferences
	}
	// Recheck visibility for the reviewer in case a app was archived mid-build.
	if x.build.Brief.AppID != "" || x.build.Published != "" {
		return nil
	}
	pages, err := x.store.RecentAppPages(ctx, 6)
	if err != nil || len(pages) == 0 {
		return err
	}
	styles := make([]pageStyle, len(pages))
	for i, page := range pages {
		styles[i] = extractStyle(page)
	}
	input["recent_styles"] = styles
	return nil
}

var cssComment = regexp.MustCompile(`(?s)/\*.*?\*/`)
var paletteProperty = regexp.MustCompile(`(?:^|[;{])\s*--(seed|paper)\s*:\s*([^;{}]+)`)
var colorLiteral = regexp.MustCompile(`(?i)^(?:#(?:[a-f0-9]{3,4}|[a-f0-9]{6}|[a-f0-9]{8})|(?:rgba?|hsla?|hwb|(?:ok)?l(?:ab|ch))\([0-9.,%+ /-]+\))$`)

// Only copy literal colours. Never forward arbitrary declarations, URLs,
// scripts or page text as design context.
func (s *pageStyle) palette(css string) {
	for _, match := range paletteProperty.FindAllStringSubmatch(cssComment.ReplaceAllString(css, ""), -1) {
		value := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(match[2]), "!important"))
		if _, named := colornames.Map[strings.ToLower(value)]; len(value) > 80 || !named && !colorLiteral.MatchString(value) {
			continue
		}
		if match[1] == "seed" {
			s.Seed = value
		} else {
			s.Paper = value
		}
	}
}

func extractStyle(page appsdata.PublishedPage) pageStyle {
	s := pageStyle{Title: page.Title}
	z := html.NewTokenizer(strings.NewReader(page.HTML))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return s
		case html.StartTagToken, html.SelfClosingTagToken:
			tag := z.Token()
			if tag.Data == "style" && z.Next() == html.TextToken {
				s.palette(string(z.Text()))
				continue
			}
			var classes []string
			var inline string
			for _, attr := range tag.Attr {
				switch attr.Key {
				case "class":
					classes = strings.Fields(attr.Val)
				case "style":
					inline = attr.Val
				}
			}
			isPage := slices.Contains(classes, "sp-page")
			if inline != "" && (isPage || tag.Data == "body" || tag.Data == "html") {
				s.palette(inline)
			}
			if isPage && s.Font == "" {
				for _, class := range classes {
					switch class {
					case "is-round", "is-serif", "is-mono":
						s.Font = class
					}
				}
			}
		}
	}
}
