package widgets

import (
	"context"
	"fmt"
	"strings"
	"unicode/utf8"

	data "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

const (
	DefaultLines = 120
	MaxLines     = 400
	MaxEdits     = 128
	pageBytes    = 16 << 10
)

func (s Service) source(ctx context.Context, work workdata.Work, id string) (data.Widget, error) {
	if !work.InteractiveChat() || !data.ValidID(id) {
		return data.Widget{}, record.ErrInvalid
	}
	return s.Store.Widget(ctx, work.SessionID, id)
}

func (s Service) Read(ctx context.Context, work workdata.Work, id string, offset, limit int64) (data.Widget, int64, error) {
	if offset < 1 || limit < 1 || limit > MaxLines {
		return data.Widget{}, 0, fmt.Errorf("%w: offset must start at 1 and limit must be 1–%d", record.ErrInvalid, MaxLines)
	}
	w, err := s.source(ctx, work, id)
	if err != nil {
		return data.Widget{}, 0, err
	}
	page, next := htmlPage(w.HTML, offset, limit)
	if page == "" {
		return data.Widget{}, 0, fmt.Errorf("%w: offset is past the last line", record.ErrInvalid)
	}
	w.HTML = page
	return w, next, nil
}

// Keep line terminators for exact edits. Treat oversized lines in minified
// HTML as consecutive UTF-8 segments so next_offset always makes progress.
func htmlPage(fragment string, offset, limit int64) (string, int64) {
	start, end := 0, 0
	for line := int64(1); end < len(fragment); line++ {
		n := min(len(fragment), end+pageBytes)
		if i := strings.IndexByte(fragment[end:n], '\n'); i >= 0 {
			n = end + i + 1
		} else if n < len(fragment) {
			for !utf8.RuneStart(fragment[n]) {
				n--
			}
		}
		if line < offset {
			start = n
		} else if line-offset >= limit || n-start > pageBytes {
			return fragment[start:end], line
		}
		end = n
	}
	return fragment[start:end], 0
}

type Edit struct {
	OldText, NewText string
}

func (s Service) Revise(ctx context.Context, work workdata.Work, id, sourceID string, edits []Edit, display, fallback string, present bool) error {
	if id == sourceID || len(edits) == 0 || len(edits) > MaxEdits {
		return record.ErrInvalid
	}
	source, err := s.source(ctx, work, sourceID)
	if err != nil {
		return err
	}
	fragment := source.HTML
	for i, edit := range edits {
		at := strings.Index(fragment, edit.OldText)
		// A second occurrence can overlap the first (e.g. "aa" in "aaa").
		if edit.OldText == "" || at < 0 || strings.Contains(fragment[at+1:], edit.OldText) {
			return fmt.Errorf("%w: edits[%d].old_text must occur exactly once in the current HTML", record.ErrInvalid, i)
		}
		fragment = fragment[:at] + edit.NewText + fragment[at+len(edit.OldText):]
	}
	if display == "" {
		display = source.DisplayText
	}
	if fallback == "" {
		fallback = source.FallbackText
	}
	return s.create(ctx, work, id, sourceID, fragment, display, fallback, present)
}
