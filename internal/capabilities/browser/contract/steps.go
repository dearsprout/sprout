package contract

import (
	"context"
	"math"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Step is a single browser.act action. Coordinates are deliberately absent:
// visual actions resolve look against the current masked screenshot.
type Step struct {
	Kind       string   `json:"kind"`
	URL        string   `json:"url,omitempty"`
	Ref        string   `json:"ref,omitempty"`
	Look       string   `json:"look,omitempty"`
	Within     string   `json:"within,omitempty"`
	Text       string   `json:"text,omitempty"`
	Mode       string   `json:"mode,omitempty"`
	Entry      string   `json:"entry,omitempty"`
	Button     string   `json:"button,omitempty"`
	Count      int      `json:"count,omitempty"`
	Checked    *bool    `json:"checked,omitempty"`
	Value      string   `json:"value,omitempty"`
	Key        string   `json:"key,omitempty"`
	Modifiers  []string `json:"modifiers,omitempty"`
	Direction  string   `json:"direction,omitempty"`
	Pages      float64  `json:"pages,omitempty"`
	Condition  string   `json:"condition,omitempty"`
	TimeoutMS  int      `json:"timeout_ms,omitempty"`
	DurationMS int      `json:"duration_ms,omitempty"`
	FromLook   string   `json:"from_look,omitempty"`
	FromWithin string   `json:"from_within,omitempty"`
	ToLook     string   `json:"to_look,omitempty"`
	ToWithin   string   `json:"to_within,omitempty"`
	DX         *float64 `json:"dx,omitempty"`
	DY         *float64 `json:"dy,omitempty"`
	Source     string   `json:"source,omitempty"`
}

type StepEngine interface {
	ExecuteStep(context.Context, Step, Grounder) (Page, error)
}

func (s Step) Valid() bool {
	for _, v := range []string{s.Ref, s.Look, s.Within, s.Text, s.Value, s.FromLook, s.ToLook, s.Source} {
		if !utf8.ValidString(v) || strings.ContainsRune(v, 0) || len(v) > 64<<10 {
			return false
		}
	}
	if s.Within != "" && (s.Look == "" || s.Ref != "") {
		return false
	}
	target := s.Ref != "" || strings.TrimSpace(s.Look) != ""
	switch s.Kind {
	case "navigate":
		return strings.HasPrefix(s.URL, "https://") || strings.HasPrefix(s.URL, "http://")
	case "back", "forward", "reload", "mouse_up":
		return !target
	case "click":
		return target && (s.Button == "" || s.Button == "left" || s.Button == "middle" || s.Button == "right") && (s.Count == 0 || s.Count == 1 || s.Count == 2)
	case "fill":
		return target && (s.Mode == "" || s.Mode == "replace" || s.Mode == "append") && (s.Entry == "" || s.Ref != "" && s.Look == "" && (s.Entry == "typing" || s.Entry == "paste"))
	case "set_checked":
		return s.Ref != "" && s.Look == "" && s.Checked != nil
	case "select":
		return s.Ref != "" && s.Look == ""
	case "press":
		return s.Look == "" && ValidKey(s.Key, s.Modifiers)
	case "scroll":
		return !math.IsNaN(s.Pages) && !math.IsInf(s.Pages, 0) && s.Pages > 0 && (s.Direction == "up" || s.Direction == "down" || s.Direction == "left" || s.Direction == "right")
	case "hover":
		return target
	case "wait":
		return (s.Ref != "") != (s.Text != "") && (s.Condition == "visible" || s.Condition == "hidden") && s.TimeoutMS >= 0 && s.TimeoutMS <= 60000
	case "hold":
		return s.Look != "" && s.Ref == "" && s.DurationMS > 0 && s.DurationMS <= 60000
	case "mouse_down":
		return s.Look != "" && s.Ref == ""
	case "mouse_move":
		return s.Ref == "" && ((s.Look != "" && s.DX == nil && s.DY == nil) || (s.Look == "" && s.DX != nil && s.DY != nil && !math.IsNaN(*s.DX) && !math.IsNaN(*s.DY) && !math.IsInf(*s.DX, 0) && !math.IsInf(*s.DY, 0)))
	case "drag":
		return s.FromLook != "" && s.ToLook != ""
	case "program":
		return strings.TrimSpace(s.Source) != "" && s.TimeoutMS >= 0
	}
	return false
}

func ValidKey(key string, modifiers []string) bool {
	seen := map[string]bool{}
	for _, m := range modifiers {
		if seen[m] {
			return false
		}
		seen[m] = true
		switch m {
		case "Shift", "Control", "Alt", "Meta":
		default:
			return false
		}
	}
	lower := strings.ToLower(key)
	if (seen["Control"] || seen["Meta"]) && (lower == "c" || lower == "v" || lower == "x") || seen["Shift"] && key == "Delete" {
		return false
	}
	if utf8.RuneCountInString(key) == 1 {
		r, _ := utf8.DecodeRuneInString(key)
		return !unicode.IsControl(r)
	}
	switch key {
	case "Enter", "Tab", "Escape", "Backspace", "Delete", "Space", "ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Home", "End", "PageUp", "PageDown":
		return true
	}
	return false
}
