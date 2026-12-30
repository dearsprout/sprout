package http

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"context"
	"encoding/json"
	"errors"
	"github.com/dearsprout/sprout/internal/features/feed"
	"golang.org/x/text/language"
	"net/http"
	"strconv"

	"github.com/dearsprout/sprout/internal/shared/telemetry"
)

type feedStore interface {
	FeedSnapshot(context.Context, *feeddata.Cursor, int) (feeddata.Snapshot, error)
	FeedPost(context.Context, string) (feeddata.Post, error)
	FeedPreferences(context.Context) (feeddata.Preferences, error)
	SetFeedBrief(context.Context, string, string) (feeddata.Preferences, error)
	FeedSchedule(context.Context) (feeddata.Schedule, error)
	SetFeedSchedule(context.Context, feeddata.Schedule) (feeddata.Schedule, error)
	FeedStatus(context.Context, bool) (feeddata.Status, error)
	VisitFeed(context.Context, []string, string) (feeddata.Visit, error)
	SetFeedReaction(context.Context, string, *feeddata.Reaction) (feeddata.Post, error)
	FeedRuns(context.Context) ([]feeddata.Run, error)
	SubmitFeedRun(context.Context, feeddata.RunRequest) (feeddata.Run, error)
	FeedEvents(context.Context, int64) ([]feeddata.Event, error)
}

func (a *feedRoutes) registerFeed(mux *http.ServeMux) {
	store, ok := a.feedStore, a.feedStore != nil
	if !ok {
		return
	}
	mux.HandleFunc("GET /api/v1/feed", func(w http.ResponseWriter, r *http.Request) {
		before, limit, ok := feedPageRequest(w, r)
		if !ok {
			return
		}
		snapshot, err := store.FeedSnapshot(r.Context(), before, limit)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, snapshot)
	})
	mux.HandleFunc("GET /api/v1/feed/posts/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validFeedID(w, id) {
			return
		}
		post, err := store.FeedPost(r.Context(), id)
		if errors.Is(err, recorderr.ErrNotFound) {
			if wireStore, ok := store.(feedWirePostStore); ok {
				post, err = wireStore.FeedWirePost(r.Context(), id)
			}
		}
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, post)
	})
	mux.HandleFunc("PUT /api/v1/feed/posts/{id}/reaction", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validFeedID(w, id) {
			return
		}
		var input struct {
			feeddata.Mutation
			Reaction json.RawMessage `json:"reaction"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		var reaction *feeddata.Reaction
		if len(input.Reaction) == 0 || json.Unmarshal(input.Reaction, &reaction) != nil || (reaction != nil && !reaction.Valid()) {
			writeError(w, http.StatusBadRequest, "reaction must be like, love, dislike or null")
			return
		}
		var post feeddata.Post
		var err error
		if management, ok := store.(feedManagementStore); ok {
			post, err = management.MutateFeedReaction(r.Context(), id, reaction, input.Mutation)
		} else if input.ID != "" || input.ExpectedRevision != nil {
			writeError(w, http.StatusBadRequest, "feed reaction revisions are unavailable")
			return
		} else {
			post, err = store.SetFeedReaction(r.Context(), id, reaction)
		}
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, post)
	})
	mux.HandleFunc("GET /api/v1/feed/preferences", func(w http.ResponseWriter, r *http.Request) {
		preferences, err := store.FeedPreferences(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, preferences)
	})
	mux.HandleFunc("PATCH /api/v1/feed/preferences", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Prompt string `json:"prompt"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		preferences, err := store.SetFeedBrief(r.Context(), input.Prompt, feedLocale(r))
		if err != nil {
			a.fail(w, r, err)
			return
		}
		a.prepareFeedTopics(r)
		writeJSON(w, http.StatusOK, preferences)
	})
	mux.HandleFunc("GET /api/v1/feed/status", func(w http.ResponseWriter, r *http.Request) {
		status, err := store.FeedStatus(r.Context(), len(a.textModels()) != 0)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		status.WireAvailable = a.feedWire != nil && a.feedWire.Available() && !status.GenerationPaused
		_, status.ManagementAvailable = store.(feedManagementStore)
		writeJSON(w, http.StatusOK, status)
	})
	mux.HandleFunc("POST /api/v1/feed/visit", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ID string `json:"id"`
		}
		if r.ContentLength != 0 && (!readJSON(w, r, &input) || (input.ID != "" && !validFeedID(w, input.ID))) {
			return
		}
		var visit feeddata.Visit
		var err error
		if management, ok := store.(feedManagementStore); ok && input.ID != "" {
			visit, err = management.VisitFeedWithID(r.Context(), input.ID, a.textModels(), feedLocale(r))
		} else {
			visit, err = store.VisitFeed(r.Context(), a.textModels(), feedLocale(r))
		}
		if err != nil {
			a.fail(w, r, err)
			return
		}
		status := http.StatusOK
		if visit.Admitted {
			status = http.StatusAccepted
		} else if !visit.Replayed {
			a.prepareFeedTopics(r)
		}
		writeJSON(w, status, visit)
	})
	mux.HandleFunc("GET /api/v1/feed/schedule", func(w http.ResponseWriter, r *http.Request) {
		schedule, err := store.FeedSchedule(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeFeedSchedule(w, schedule)
	})
	mux.HandleFunc("PUT /api/v1/feed/schedule", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			Policy        string `json:"policy"`
			Enabled       *bool  `json:"enabled"`
			Time          string `json:"time"`
			TimeZone      string `json:"timeZone"`
			Revision      *int64 `json:"revision"`
			NotifyEdition *bool  `json:"notifyEdition"`
		}
		if !readJSON(w, r, &input) {
			return
		}
		if input.Enabled == nil || input.Revision == nil || *input.Revision < 0 {
			writeError(w, http.StatusBadRequest, "enabled and a non-negative revision are required")
			return
		}
		notify := false
		if input.NotifyEdition != nil {
			notify = *input.NotifyEdition
		}
		schedule, err := store.SetFeedSchedule(r.Context(), feeddata.Schedule{
			NotifyEdition: notify, NotifyEditionSet: input.NotifyEdition != nil,
			Policy: input.Policy, Enabled: *input.Enabled, Time: input.Time, TimeZone: input.TimeZone, Revision: *input.Revision,
		})
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeFeedSchedule(w, schedule)
	})
	mux.HandleFunc("GET /api/v1/feed/runs", func(w http.ResponseWriter, r *http.Request) {
		runs, err := store.FeedRuns(r.Context())
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, nonnil(runs))
	})
	mux.HandleFunc("POST /api/v1/feed/runs", func(w http.ResponseWriter, r *http.Request) {
		var input feeddata.RunRequest
		if !readJSON(w, r, &input) || !validID(w, input.SessionID) ||
			(input.ID != "" && !validFeedID(w, input.ID)) ||
			(input.ImageArtifactID != "" && !validID(w, input.ImageArtifactID)) {
			return
		}
		model := a.modelRequest(input.Model)
		input.ModelRequest = &model
		run, err := store.SubmitFeedRun(r.Context(), input)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, run)
	})
	mux.HandleFunc("GET /api/v1/feed/events", func(w http.ResponseWriter, r *http.Request) {
		streamEvents(a.httpCore, w, r, "feed.updated", nil, store.FeedEvents, func(e feeddata.Event) int64 { return e.Revision })
	})
	a.registerFeedWire(mux)
	a.registerFeedMedia(mux)
	if management, ok := store.(feedManagementStore); ok {
		a.registerFeedManagement(mux, management)
	}
}

func feedPageRequest(w http.ResponseWriter, r *http.Request) (*feeddata.Cursor, int, bool) {
	before, err := feed.DecodeCursor(r.URL.Query().Get("cursor"))
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid_cursor")
		return nil, 0, false
	}
	limit := 24
	if value := r.URL.Query().Get("limit"); value != "" {
		limit, err = strconv.Atoi(value)
		if err != nil || limit < 1 || limit > feeddata.MaxPage {
			writeError(w, http.StatusBadRequest, "invalid feed page size")
			return nil, 0, false
		}
	}
	return before, limit, true
}

func (a *feedRoutes) prepareFeedTopics(r *http.Request) {
	if a.feedTopicPlan == nil {
		return
	}
	if err := a.feedTopicPlan(r.Context(), a.textModels()); err != nil {
		a.logger.WarnContext(r.Context(), "feed topic plan could not be queued", telemetry.FailureAt("feed.queue_topic_plan", err))
	}
}

func writeFeedSchedule(w http.ResponseWriter, schedule feeddata.Schedule) {
	writeJSON(w, http.StatusOK, struct {
		feeddata.Schedule
		MaxHourlyPulses int `json:"maxHourlyPulses"`
	}{schedule, feeddata.MaxDailyPulses})
}

func feedLocale(r *http.Request) string {
	value := r.Header.Get("Accept-Language")
	if value == "" || len(value) > 1024 {
		return ""
	}
	tags, _, err := language.ParseAcceptLanguage(value)
	if err != nil || len(tags) == 0 || tags[0] == language.Und {
		return ""
	}
	return tags[0].String()
}

func validFeedID(w http.ResponseWriter, value string) bool {
	if !feeddata.ValidID(value) {
		writeError(w, http.StatusBadRequest, "invalid feed ID")
		return false
	}
	return true
}
