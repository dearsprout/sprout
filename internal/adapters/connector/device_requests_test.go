package connector

import (
	"encoding/json"
	"errors"
	"testing"
	"time"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func TestDeviceLongPollAndReceipts(t *testing.T) {
	h := newDeviceHub()
	ctx := t.Context()
	got := make(chan []cc.DeviceRequest)
	go func() { got <- h.poll(ctx, "a", time.Second) }()
	deadline := time.Now().Add(time.Second)
	for {
		h.mu.Lock()
		if h.polls["a"].online() {
			break
		}
		h.mu.Unlock()
		if time.Now().After(deadline) {
			t.Fatal("poll not registered")
		}
		time.Sleep(time.Millisecond)
	}
	req := h.enqueueLocked("a", cc.DeviceRequest{Capability: "reminders", Operation: "reminders.delete", Write: true})
	h.mu.Unlock()
	if list := <-got; len(list) != 1 || list[0].ID != req.ID {
		t.Fatal(list)
	}
	if list := h.poll(ctx, "a", 0); len(list) != 1 || list[0].ID != req.ID {
		t.Fatal(list)
	}
	ok := cc.DeviceResult{Status: "ok", Output: json.RawMessage(`{"deleted":true}`)}
	if err := h.complete("b", req.ID, ok); !errors.Is(err, cc.ErrDeviceConflict) {
		t.Fatal(err)
	}
	if err := h.complete("a", req.ID, ok); err != nil {
		t.Fatal(err)
	}
	if v, err := h.await(ctx, req); err != nil || v.Status != "ok" {
		t.Fatal(err)
	}
	if h.complete("a", req.ID, ok) != nil || len(h.poll(ctx, "a", 0)) != 0 {
		t.Fatal("idempotence")
	}
	h.timeout = 10 * time.Millisecond
	h.mu.Lock()
	r := h.enqueueLocked("a", cc.DeviceRequest{Write: true})
	h.mu.Unlock()
	h.poll(ctx, "a", 0)
	if _, err := h.await(ctx, r); !errors.Is(err, cc.ErrInvocationUnknown) {
		t.Fatal(err)
	}
	if h.complete("a", r.ID, ok) == nil || len(h.poll(ctx, "a", 0)) > 0 {
		t.Fatal("expired request redelivered")
	}
}
