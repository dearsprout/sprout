package http

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

func (a *workspaceRoutes) fsEvents(w http.ResponseWriter, r *http.Request) {
	select {
	case a.streams <- struct{}{}:
		defer func() { <-a.streams }()
	default:
		writeError(w, 503, "capacity")
		return
	}
	connID := r.URL.Query().Get("connId")
	after := r.Header.Get("Last-Event-ID")
	if after == "" {
		after = r.URL.Query().Get("afterSeq")
	}
	wake := a.workspaceFS.EventChanges()
	records, next, err := a.workspaceFS.Events(connID, after)
	if err != nil {
		fsError(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	if r.Method == http.MethodHead {
		return
	}
	rc := http.NewResponseController(w)
	send := func(value string) bool {
		_ = rc.SetWriteDeadline(time.Now().Add(10 * time.Second))
		_, err := io.WriteString(w, value)
		if err == nil {
			err = rc.Flush()
		}
		_ = rc.SetWriteDeadline(time.Time{})
		return err == nil
	}
	if !send(": connected\n\n") {
		return
	}

	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		for _, e := range records {
			data, _ := json.Marshal(e)
			if !send(fmt.Sprintf("event: %s\nid: %s\ndata: %s\n\n", e.Type, e.ID, data)) {
				return
			}
		}
		after = next
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if !send(": keepalive\n\n") {
				return
			}
		case <-wake:
		}
		wake = a.workspaceFS.EventChanges()
		records, next, err = a.workspaceFS.Events(connID, after)
		if err != nil {
			return
		}
	}
}
