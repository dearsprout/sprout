package http

import (
	"context"
	"net/http"

	"github.com/dearsprout/sprout/internal/features/feed"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type feedRoutes struct {
	*httpCore
	feedStore         feedStore
	feedWireJobStore  feedWireJobStore
	feedWirePostStore feedWirePostStore
	feedImageStore    feedImageStore
	feedTopicPlan     func(context.Context, []string) error
	feedWire          feed.WireService
	modelRequest      func(requested string) workdata.ModelRequest
	textModels        func() []string
}

func (a *feedRoutes) register(mux *http.ServeMux) {
	a.registerFeed(mux)
}
