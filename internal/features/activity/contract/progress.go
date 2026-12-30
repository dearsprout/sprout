package contract

import (
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/job/progress"
)

// An idle coordinator cannot hide work in a running child.
func currentPriority(s *Section) int {
	switch s.Current.Kind {
	case progress.Preparing, progress.Children, progress.Queued:
		return 0
	default:
		return 1
	}
}

// Follow is shared by receipt projection, progress-only updates and summaries.
// A late summary may name the thread but can never set its running status.
func (t *Thread) Follow(sections []Section) {
	if t.Status != "running" {
		return
	}
	mainActive := false
	var focus, active *Section
	for i := range sections {
		s := &sections[i]
		if s.Order == 0 && (s.Status == "running" || s.Status == "queued") {
			mainActive = true
		}
		if s.Order > 0 && (s.Status == "running" || s.Status == "queued") {
			active = s
		}
		if s.Current == nil {
			continue
		}
		if s.Current.Kind == progress.Input {
			focus = s
			break
		}
		if focus == nil || currentPriority(s) > currentPriority(focus) ||
			(currentPriority(s) == currentPriority(focus) && s.Current.Started.After(focus.Current.Started)) {
			focus = s
		}
	}
	if focus != nil {
		t.StatusTitle = focus.Current.Label
	} else {
		focus = active
	}
	if !mainActive && focus != nil && focus.Order != 0 {
		_, name, found := strings.Cut(focus.Title, " · ")
		if !found {
			name = focus.Title
		}
		t.Subtitle = name
	}
}
