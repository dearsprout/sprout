package http

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"time"

	skinsapi "github.com/dearsprout/sprout/internal/features/skins/api"
)

type skinRoutes struct {
	*httpCore
	service skinsapi.Directory
}

func (a *skinRoutes) register(mux *http.ServeMux) {
	if a.service == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/skins", a.list)
	mux.HandleFunc("PUT /api/v1/skins/current", a.set)
	mux.HandleFunc("GET /api/v1/skins/events", a.events)
	mux.HandleFunc("GET /api/v1/skins/{id}/{fingerprint}/{path...}", a.asset)
}

func (a *skinRoutes) list(w http.ResponseWriter, r *http.Request) {
	view, err := a.service.List(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *skinRoutes) set(w http.ResponseWriter, r *http.Request) {
	var change struct {
		Revision     *int64  `json:"revision"`
		SkinID       *string `json:"skinId"`
		BubbleSource *string `json:"bubbleSource"`
	}
	if !readJSON(w, r, &change) {
		return
	}
	view, err := a.service.Select(r.Context(), change.Revision, change.SkinID, change.BubbleSource)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, view)
}

func (a *skinRoutes) asset(w http.ResponseWriter, r *http.Request) {
	file := r.PathValue("path")
	asset, ok := a.service.Asset(r.PathValue("id"), r.PathValue("fingerprint"), file)
	if !ok {
		writeError(w, 404, "not_found")
		return
	}
	w.Header().Set("Content-Type", asset.Type)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	if asset.Type == "image/svg+xml" {
		w.Header().Set("Content-Security-Policy", "default-src 'none'; script-src 'none'; object-src 'none'; base-uri 'none'; frame-ancestors 'none'; sandbox")
	}
	http.ServeContent(w, r, file, time.Time{}, bytes.NewReader(asset.Data))
}

func (a *skinRoutes) events(w http.ResponseWriter, r *http.Request) {
	select {
	case a.streams <- struct{}{}:
		defer func() { <-a.streams }()
	default:
		writeError(w, http.StatusServiceUnavailable, "capacity")
		return
	}
	wake := a.watchEvents()
	current, err := a.service.List(r.Context())
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream; charset=utf-8")
	w.Header().Set("X-Accel-Buffering", "no")
	if r.Method == http.MethodHead {
		w.WriteHeader(http.StatusOK)
		return
	}
	controller := http.NewResponseController(w)
	write := func(frame string) error {
		_ = controller.SetWriteDeadline(time.Now().Add(10 * time.Second))
		defer controller.SetWriteDeadline(time.Time{})
		if _, err := io.WriteString(w, frame); err != nil {
			return err
		}
		return controller.Flush()
	}
	publish := func(rev int64) error {
		return write(fmt.Sprintf("event: skins.updated\ndata: {\"revision\":%d}\n\n", rev))
	}
	if publish(current.Revision) != nil {
		return
	}
	interval := eventRescan
	if wake == nil {
		interval = time.Second
	}
	poll := time.NewTicker(interval)
	defer poll.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-heartbeat.C:
			if write(": keepalive\n\n") != nil {
				return
			}
			continue
		case <-wake:
			settleEvents(r.Context())
		case <-poll.C:
		}
		wake = a.watchEvents()
		view, err := a.service.List(r.Context())
		if err != nil {
			return
		}
		if view.Revision != current.Revision {
			if publish(view.Revision) != nil {
				return
			}
			current = view
		}
	}
}
