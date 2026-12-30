package http

import (
	"fmt"
	"strings"
	"testing"

	b "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

func TestLivePointerPinsDownFrameAcrossScreencastEviction(t *testing.T) {
	c := browserStreamControl{used: make(map[string]struct{})}
	f := b.StreamFrame{ID: strings.Repeat("1", 32), Revision: 3, LiveFrame: b.LiveFrame{TabID: "tab-A"}}
	c.remember(f)
	x, y := 30, 50
	in := browserStreamInput{Type: "input", ActionID: "down", Kind: "pointer_down", GestureID: "drag-A", FrameID: f.ID, TabID: f.TabID, Revision: f.Revision, X: &x, Y: &y}
	if _, _, ack := c.prepare(in); ack.Code != "" {
		t.Fatal(ack.Code)
	}
	for i := range 32 {
		next := f
		next.ID = fmt.Sprintf("%032d", i+20)
		c.remember(next)
	}
	in.Kind, in.ActionID = "pointer_move", "move"
	if _, pinned, ack := c.prepare(in); ack.Code != "" || pinned.ID != f.ID {
		t.Fatalf("lost drag frame: %+v", ack)
	}
	in.ActionID, in.GestureID = "foreign", "drag-B"
	if _, _, ack := c.prepare(in); ack.Code != "stale_gesture" {
		t.Fatalf("foreign drag admitted: %+v", ack)
	}
	in.ActionID, in.GestureID, in.TabID = "other-tab", "drag-A", "tab-B"
	if _, _, ack := c.prepare(in); ack.Code != "stale_gesture" {
		t.Fatalf("foreign tab admitted: %+v", ack)
	}
	in.ActionID, in.TabID, in.Kind = "up", f.TabID, "pointer_up"
	if _, _, ack := c.prepare(in); ack.Code != "" {
		t.Fatal(ack.Code)
	}
}

func TestLivePointerQueueRetainsEdgesAndLatestHumanPoint(t *testing.T) {
	queue := []browserStreamInput{{Kind: "pointer_down", GestureID: "a"}}
	for i := range 200 {
		var ok bool
		queue, ok = enqueueBrowserInput(queue, browserStreamInput{Kind: "pointer_move", GestureID: "a", ActionID: fmt.Sprint(i)})
		if !ok || len(queue) > 64 {
			t.Fatal("motion overflow")
		}
	}
	queue, ok := enqueueBrowserInput(queue, browserStreamInput{Kind: "pointer_up", GestureID: "a"})
	if !ok || queue[0].Kind != "pointer_down" || queue[len(queue)-1].Kind != "pointer_up" || queue[len(queue)-2].ActionID != "199" {
		t.Fatalf("lost edge/latest point: %+v", queue)
	}
	for i := range queue {
		queue[i].Kind = "pointer_down"
	}
	if _, ok := enqueueBrowserInput(queue, browserStreamInput{Kind: "pointer_up"}); ok {
		t.Fatal("edge flood must terminate control, not discard an edge")
	}
}
