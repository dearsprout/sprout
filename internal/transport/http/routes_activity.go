package http

import (
	"context"
	"net/http"

	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
	voiceapi "github.com/dearsprout/sprout/internal/features/voice/contract"
)

type activityPort interface {
	AssistantStatus(context.Context, string) (activitydata.AssistantStatus, error)
}

type activityRoutes struct {
	incoming voiceapi.IncomingAPI
	*httpCore
	store       activityPort
	statusFeeds assistantStatusFeeds
}

func (a *activityRoutes) register(mux *http.ServeMux) {
	a.registerActivity(mux)
	mux.HandleFunc("GET /api/v1/sessions/{id}/assistant-status", a.assistantStatus)
	mux.HandleFunc("GET /api/v1/sessions/{id}/assistant-status/events", a.assistantStatusEvents)
}
