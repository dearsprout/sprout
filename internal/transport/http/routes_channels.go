package http

import (
	"context"
	"errors"
	channel "github.com/dearsprout/sprout/internal/transport/channels"
	"net/http"
	"time"
)

type channelRoutes struct {
	*httpCore
	channels *channel.Catalog
}

func (a *channelRoutes) register(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/channels", a.listChannels)
	mux.HandleFunc("GET /api/v1/channels/{id}", a.getChannel)
}

func (a *channelRoutes) listChannels(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	items, err := a.channels.List(ctx)
	if err != nil {
		a.channelError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, items)
}

func (a *channelRoutes) getChannel(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID(w, id) {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Second)
	defer cancel()
	item, err := a.channels.Get(ctx, id)
	if err != nil {
		a.channelError(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, item)
}

func (a *channelRoutes) channelError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, channel.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, "channel status unavailable")
	case errors.Is(err, channel.ErrNotFound):
		writeError(w, http.StatusNotFound, "channel not found")
	default:
		a.fail(w, r, err)
	}
}
