package http

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	widgetdata "github.com/dearsprout/sprout/internal/features/widgets/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (a *conversationRoutes) sessions(w http.ResponseWriter, r *http.Request) {
	kind := chatdata.SessionKind(r.URL.Query().Get("kind"))
	if kind != "" && !kind.Valid() {
		writeError(w, http.StatusBadRequest, "invalid session kind")
		return
	}
	view := r.URL.Query().Get("view")
	var found []chatdata.Session
	var err error
	switch view {
	case "", "active":
		found, err = a.store.Sessions(r.Context(), kind)
	case "archived":
		store, ok := a.store.(sessionLifecycleStore)
		if !ok {
			writeError(w, http.StatusServiceUnavailable, "archived session view is unavailable")
			return
		}
		found, err = store.SessionsByView(r.Context(), kind, true)
	default:
		writeError(w, http.StatusBadRequest, "invalid session view")
		return
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	batch := appBatch{}
	for i := range found {
		batch.session(&found[i])
	}
	a.writeApps(w, r, http.StatusOK, nonnil(found), batch)
}

func (a *conversationRoutes) createSession(w http.ResponseWriter, r *http.Request) {
	var input chatdata.SessionInput
	if !readJSON(w, r, &input) {
		return
	}
	for _, id := range []string{input.ID, input.SourceSessionID, input.SourceMessageID} {
		if id != "" && !validID(w, id) {
			return
		}
	}
	input.Title = strings.TrimSpace(input.Title)
	if len(input.Title) > 300 {
		writeError(w, http.StatusBadRequest, "session title is too long")
		return
	}
	if strings.ContainsRune(input.Title, 0) {
		writeError(w, http.StatusBadRequest, "invalid session title")
		return
	}
	session, err := a.store.CreateSession(r.Context(), input)
	if err != nil {
		a.failSessionChange(w, r, err)
		return
	}
	a.writeSession(w, r, http.StatusCreated, &session, &session)
}

func messageLimit(value string) (int, bool) {
	if value == "" {
		return 200, true
	}
	n, err := strconv.Atoi(value)
	return n, err == nil && n >= 1 && n <= 1000
}

func (a *conversationRoutes) messages(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if !validID(w, id) {
		return
	}
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid history query")
		return
	}
	limit, ok := messageLimit(query.Get("limit"))
	if !ok {
		writeError(w, http.StatusBadRequest, "invalid history limit")
		return
	}
	var found []chatdata.Message
	var eventCursor int64
	hasEventCursor := false
	if anchors, around := query["around"]; around {
		if len(anchors) != 1 {
			writeError(w, http.StatusBadRequest, "expected one history anchor")
			return
		}
		anchor := anchors[0]
		if !chatdata.ValidMessageID(anchor) {
			a.fail(w, r, recorderr.ErrNotFound)
			return
		}
		found, err = a.store.MessagesAround(r.Context(), id, anchor, limit)
	} else {
		// Read the cursor before the message snapshot so an event committed in between is never missed.
		eventCursor, err = a.store.SessionEventCursor(r.Context(), id)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		hasEventCursor = true
		found, err = a.store.Messages(r.Context(), id, limit)
	}
	if err != nil {
		a.fail(w, r, err)
		return
	}
	if err := a.messageIcons(r.Context(), found); err != nil {
		a.fail(w, r, err)
		return
	}
	if hasEventCursor {
		w.Header().Set("X-Sprout-Event-Cursor", strconv.FormatInt(eventCursor, 10))
	}
	writeJSON(w, http.StatusOK, nonnil(found))
}

type messageInput struct {
	ID            string                  `json:"id"`
	Text          string                  `json:"text"`
	Attachments   []string                `json:"attachments"`
	Model         string                  `json:"model"`
	GoalCategory  workdata.GoalCategory   `json:"goalCategory"`
	FeedPostID    string                  `json:"feedPostId"`
	ReplyTo       replyTarget             `json:"replyTo,omitzero"`
	StickerID     string                  `json:"stickerId,omitempty"`
	GoalReference *workdata.GoalReference `json:"goalReference"`
	GoalIntent    workdata.GoalIntent     `json:"goalIntent"`
	TargetWorkID  string                  `json:"targetWorkId"`
}

// Decode explicit nulls and empty arrays separately from omitted fields.
// Empty arrays still participate in the source media type check.
type replyTarget struct {
	chatdata.ReplyInput
	problem string
}

func (t *replyTarget) UnmarshalJSON(raw []byte) error {
	var in struct {
		MessageID  string                     `json:"messageId"`
		ArtifactID json.RawMessage            `json:"artifactId"`
		WidgetID   json.RawMessage            `json:"widgetId"`
		StickerID  json.RawMessage            `json:"stickerId"`
		Points     *[]struct{ X, Y *float64 } `json:"points"`
		Times      *[]*float64                `json:"times"`
	}
	in.Points = new([]struct{ X, Y *float64 })
	in.Times = new([]*float64)
	*t = replyTarget{}
	if json.Unmarshal(raw, &in) != nil {
		t.problem = chatdata.ErrInvalidReplyImage.Error()
		return nil
	}
	if !chatdata.ValidMessageID(in.MessageID) {
		t.problem = "invalid replyTo.messageId"
		return nil
	}
	t.MessageID = in.MessageID
	if in.StickerID != nil && (json.Unmarshal(in.StickerID, &t.StickerID) != nil || !stickerdata.ValidID(t.StickerID) || in.WidgetID != nil || in.ArtifactID != nil) {
		t.problem = "invalid replyTo.stickerId"
		return nil
	}
	if in.WidgetID != nil && (json.Unmarshal(in.WidgetID, &t.WidgetID) != nil || !widgetdata.ValidID(t.WidgetID) || in.ArtifactID != nil) {
		t.problem = "invalid replyTo.widgetId"
		return nil
	}
	t.problem = chatdata.ErrInvalidReplyImage.Error()
	if in.Points == nil || in.Times == nil || len(*in.Points) > chatdata.MaxReplyAnnotations || len(*in.Times) > chatdata.MaxReplyAnnotations {
		return nil
	}
	if in.ArtifactID != nil || *in.Points != nil || *in.Times != nil {
		img := &chatdata.ReplyImage{}
		if json.Unmarshal(in.ArtifactID, &img.ArtifactID) != nil {
			return nil
		}
		if points := *in.Points; points != nil {
			img.Points = make([]chatdata.ImagePoint, len(points))
			for n, p := range points {
				if p.X == nil || p.Y == nil {
					return nil
				}
				img.Points[n] = chatdata.ImagePoint{X: *p.X, Y: *p.Y}
			}
		}
		if times := *in.Times; times != nil {
			img.Times = make([]float64, len(times))
			for n, v := range times {
				if v == nil {
					return nil
				}
				img.Times[n] = *v
			}
		}
		if !img.Valid() {
			return nil
		}
		t.ReplyImage = img
	}
	t.problem = ""
	return nil
}

func (t replyTarget) input() *chatdata.ReplyInput {
	if t.MessageID == "" {
		return nil
	}
	return &t.ReplyInput
}

type workInputStore interface {
	SubmitWorkInput(context.Context, string, string, string, string, ...string) (workdata.Work, error)
}

func (a *conversationRoutes) submission(sessionID string, input messageInput) (workdata.Submission, int, string) {
	if input.TargetWorkID != "" {
		return workdata.Submission{}, http.StatusBadRequest, "work input requires an existing chat"
	}
	if input.ID == "" {
		input.ID = recorderr.NewID()
	}
	if !isID(sessionID) || !isID(input.ID) {
		return workdata.Submission{}, http.StatusBadRequest, "invalid or missing ID"
	}
	if !validMessageContent(input.Text, input.Attachments, input.StickerID) {
		return workdata.Submission{}, http.StatusBadRequest, "invalid message text or attachments"
	}
	if input.GoalCategory != "" && !input.GoalCategory.Valid() {
		return workdata.Submission{}, http.StatusBadRequest, "invalid goal category"
	}
	if input.FeedPostID != "" && !feeddata.ValidID(input.FeedPostID) {
		return workdata.Submission{}, http.StatusBadRequest, "invalid feed post ID"
	}
	if input.ReplyTo.problem != "" {
		return workdata.Submission{}, http.StatusBadRequest, input.ReplyTo.problem
	}
	var goal workdata.GoalReference
	if input.GoalReference != nil {
		goal = *input.GoalReference
		if !goal.Valid() {
			return workdata.Submission{}, http.StatusBadRequest, "invalid goal reference"
		}
	}
	if input.GoalIntent != "" {
		if input.GoalIntent != workdata.GoalIntentAddSubgoal || input.GoalReference == nil {
			return workdata.Submission{}, http.StatusBadRequest, "a child goal action requires a valid goal reference"
		}
		if _, ok := a.store.(goalTreeStore); !ok {
			return workdata.Submission{}, http.StatusBadRequest, "child goal actions are unavailable"
		}
	}
	model := a.modelRequest(input.Model)
	return workdata.Submission{ID: input.ID, SessionID: sessionID, Kind: workdata.KindChat, Text: input.Text, Attachments: input.Attachments, ModelRequest: &model,
		GoalCategory: input.GoalCategory, FeedPostID: input.FeedPostID, ReplyTo: input.ReplyTo.input(), StickerID: input.StickerID,
		GoalReference: goal, GoalIntent: input.GoalIntent}, 0, ""
}

func validMessageContent(text string, attachments []string, stickerID string) bool {
	if stickerID != "" {
		return len(attachments) == 0 && !strings.ContainsRune(text, 0) && len(text) <= 200_000
	}
	return !strings.ContainsRune(text, 0) && len(text) <= 200_000 &&
		(strings.TrimSpace(text) != "" || len(attachments) != 0) && artifactsdata.ValidUploadIDs(attachments)
}

func (a *conversationRoutes) submit(w http.ResponseWriter, r *http.Request) {
	var input messageInput
	if !readJSON(w, r, &input) {
		return
	}
	if len(input.Attachments) != 0 && input.TargetWorkID != "" {
		writeError(w, http.StatusBadRequest, "attachments require a new chat message")
		return
	}
	if input.TargetWorkID != "" {
		if input.Model != "" || input.GoalCategory != "" || input.FeedPostID != "" ||
			input.ReplyTo != (replyTarget{}) || input.GoalReference != nil || input.GoalIntent != "" ||
			!isID(input.TargetWorkID) {
			writeError(w, http.StatusBadRequest, "provide only a message and an active target work")
			return
		}
		target := input.TargetWorkID
		input.TargetWorkID = ""
		submission, status, message := a.submission(r.PathValue("id"), input)
		if status != 0 {
			writeError(w, status, message)
			return
		}
		if _, ok := a.messageInstallation(w, r); !ok {
			return
		}
		store, ok := a.store.(workInputStore)
		if !ok {
			writeError(w, http.StatusNotImplemented, "work input is unavailable")
			return
		}
		work, err := store.SubmitWorkInput(r.Context(), submission.SessionID, target, submission.ID, submission.Text, submission.StickerID)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, work)
		return
	}
	submission, status, message := a.submission(r.PathValue("id"), input)
	if status != 0 {
		writeError(w, status, message)
		return
	}
	installationID, ok := a.messageInstallation(w, r)
	if !ok {
		return
	}
	submission.InstallationID = installationID
	work, err := a.store.Submit(r.Context(), submission)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, work)
}
