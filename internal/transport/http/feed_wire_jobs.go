package http

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"

	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/features/feed"
	"net/http"
	"strconv"
	"time"
)

type feedWireJobStore interface {
	QueueFeedWire(context.Context, feeddata.WireRequest, []string) (feeddata.WireBatch, error)
	FeedWireProgress(context.Context, string, int) (feeddata.WireProgress, error)
}

func (a *feedRoutes) registerFeedWireJobs(mux *http.ServeMux, store feedWireJobStore) {
	mux.HandleFunc("POST /api/v1/feed/wire/batches", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ID string `json:"id"`
		}
		if !readJSON(w, r, &input) || !validFeedID(w, input.ID) {
			return
		}
		var candidates []string
		if a.feedWire != nil {
			candidates = a.feedWire.Candidates()
		}
		batch, err := store.QueueFeedWire(r.Context(), feeddata.WireRequest{ID: input.ID, Locale: feedLocale(r)}, candidates)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		status := http.StatusOK
		if batch.Status == "queued" || batch.Status == "running" {
			status = http.StatusAccepted
		}
		writeJSON(w, status, batch)
	})
	mux.HandleFunc("GET /api/v1/feed/wire/batches/{id}/stream", func(w http.ResponseWriter, r *http.Request) {
		a.readWireJob(w, r, store)
	})
}

type wireJobFrame struct {
	feed.WireFrame
	Seq    int    `json:"seq,omitempty"`
	Status string `json:"status,omitempty"`
}

func (a *feedRoutes) readWireJob(w http.ResponseWriter, r *http.Request, store feedWireJobStore) {
	id := r.PathValue("id")
	if !validFeedID(w, id) {
		return
	}
	after := 0
	if value := r.URL.Query().Get("afterSeq"); value != "" {
		var err error
		after, err = strconv.Atoi(value)
		if err != nil || after < 0 || after > feeddata.MaxWireUnits {
			writeError(w, http.StatusBadRequest, "invalid wire sequence")
			return
		}
	}
	progress, err := store.FeedWireProgress(r.Context(), id, after)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Type", "application/x-ndjson")
	rc := http.NewResponseController(w)
	encoder := json.NewEncoder(w)
	defer func() { _ = rc.SetWriteDeadline(time.Time{}) }()
	emit := func(frame wireJobFrame) error {
		if err := rc.SetWriteDeadline(time.Now().Add(8 * time.Second)); err != nil && !errors.Is(err, http.ErrNotSupported) {
			return err
		}
		if err := encoder.Encode(wireLists(frame)); err != nil {
			return err
		}
		return rc.Flush()
	}
	tick := time.NewTicker(500 * time.Millisecond)
	defer tick.Stop()
	streamLimit := time.NewTimer(feeddata.WireQueueBudget + feeddata.WireRunBudget + 15*time.Second)
	defer streamLimit.Stop()
	var lastStatus string
	var lastFrame time.Time
	for {
		if progress.Status != "finished" && (lastStatus != progress.Status || time.Since(lastFrame) >= 10*time.Second) {
			if err := emit(wireJobFrame{Status: progress.Status}); err != nil {
				return
			}
			lastStatus, lastFrame = progress.Status, time.Now()
		}
		for _, receipt := range progress.Receipts {
			if err := emit(wireJobFrame{Seq: receipt.Seq, WireFrame: feed.WireFrame{UnitKey: receipt.Post.ID, Unit: &receipt.Post}}); err != nil {
				return
			}
			after, lastFrame = receipt.Seq, time.Now()
		}
		if progress.Status == "finished" {
			_ = emit(wireJobFrame{Status: progress.Status, WireFrame: feed.WireFrame{Done: true, Units: &progress.Units, Reason: progress.Reason}})
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-streamLimit.C:
			return
		case <-tick.C:
		}
		progress, err = store.FeedWireProgress(r.Context(), id, after)
		if err != nil {
			return
		}
	}
}
