// Package widgets owns chat-only HTML fragments and versioned JSON state.
package widgets

import (
	"context"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
	"golang.org/x/net/html"
)

type Store interface {
	Widget(context.Context, string, string) (data.Widget, error)
	WidgetReceipt(context.Context, workdata.Work, string, bool) (bool, error)
	CreateWidget(context.Context, workdata.Work, data.Widget, string, bool) error
	PresentWidget(context.Context, workdata.Work, string) error
}

type Service struct{ Store Store }

func (s Service) Create(ctx context.Context, work workdata.Work, id, fragment, display, fallback string, present bool) error {
	return s.create(ctx, work, id, "", fragment, display, fallback, present)
}

func (s Service) create(ctx context.Context, work workdata.Work, id, sourceID, fragment, display, fallback string, present bool) error {
	if !work.InteractiveChat() || !data.ValidID(id) {
		return record.ErrInvalid
	}
	if err := validateHTML(fragment); err != nil {
		return err
	}
	display, fallback = strings.TrimSpace(display), strings.TrimSpace(fallback)
	for _, v := range []string{display, fallback} {
		if !utf8.ValidString(v) || utf8.RuneCountInString(v) > 120 || strings.ContainsFunc(v, unicode.IsControl) {
			return fmt.Errorf("%w: display_text and fallback_text must be single lines of at most 120 characters", record.ErrInvalid)
		}
	}
	if fallback == "" {
		fallback = display
	}
	if fallback == "" {
		fallback = "互动卡片"
	}
	if display == "" {
		display = fallback
	}
	return s.Store.CreateWidget(ctx, work, data.Widget{ID: id, SessionID: work.SessionID, Kind: "html", HTML: fragment, DisplayText: display, FallbackText: fallback}, sourceID, present)
}

func validateHTML(fragment string) error {
	if len(fragment) > data.MaxHTML || !utf8.ValidString(fragment) || strings.ContainsRune(fragment, 0) || strings.TrimSpace(fragment) == "" {
		return fmt.Errorf("%w: expected a nonempty UTF-8 HTML fragment up to 1 MiB", record.ErrInvalid)
	}
	z := html.NewTokenizer(strings.NewReader(fragment))
	for {
		switch z.Next() {
		case html.ErrorToken:
			return nil
		case html.DoctypeToken:
			return fmt.Errorf("%w: omit document wrappers from the HTML fragment", record.ErrInvalid)
		case html.StartTagToken, html.SelfClosingTagToken, html.EndTagToken:
			name, more := z.TagName()
			switch string(name) {
			case "script", "input":
				for more {
					key, value, next := z.TagAttr()
					more = next
					if string(name) == "script" && (string(key) == "src" || string(key) == "href" || string(key) == "xlink:href") {
						return fmt.Errorf("%w: inline scripts only", record.ErrInvalid)
					}
					if string(name) == "input" && string(key) == "type" && strings.EqualFold(string(value), "file") {
						return fmt.Errorf("%w: file inputs are not supported", record.ErrInvalid)
					}
				}
			case "html", "head", "body", "base", "meta", "link", "form", "iframe", "object", "embed", "audio", "video":
				return fmt.Errorf("%w: unsupported widget element %s", record.ErrInvalid, name)
			}
		}
	}
}

func (s Service) Present(ctx context.Context, work workdata.Work, id string) error {
	if !work.InteractiveChat() || !data.ValidID(id) {
		return record.ErrInvalid
	}
	return s.Store.PresentWidget(ctx, work, id)
}
