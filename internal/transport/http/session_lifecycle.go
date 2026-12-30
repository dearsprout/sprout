package http

import (
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"context"
	"encoding/json"
	"errors"
	"net/http"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type sessionLifecycleStore interface {
	SessionsByView(context.Context, chatdata.SessionKind, bool) ([]chatdata.Session, error)
	StartSideChat(context.Context, chatdata.SessionInput, workdata.Submission) (workdata.SessionFirstMessage, error)
	ChangeSession(context.Context, string, chatdata.SessionChange) (chatdata.Session, error)
	DeleteSession(context.Context, string) error
	SessionInventoryEvents(context.Context, int64) ([]chatdata.SessionEvent, error)
}

type pinnedSideChatStore interface {
	MovePinnedSideChat(context.Context, string, chatdata.SideChatPinPosition) error
}

func (a *conversationRoutes) registerSessionLifecycle(mux *http.ServeMux) {
	store, ok := a.store.(sessionLifecycleStore)
	if !ok {
		return
	}
	_, goalTreeActions := a.store.(goalTreeStore)
	_, taskArchiveActions := a.store.(taskArchiveStore)
	_, scheduledTaskDirectory := a.store.(taskDirectoryStore)
	_, messageActions := a.store.(messageActionStore)
	_, activityFeed := a.store.(activityStore)
	_, targetedWorkInputs := a.store.(workInputStore)
	pins, pinnedSideChatOrder := a.store.(pinnedSideChatStore)
	mux.HandleFunc("GET /api/v1/sessions/capabilities", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, struct {
			WorkspaceFiles             bool `json:"workspaceFiles,omitempty"`
			ArchiveMovesTasksToPrimary bool `json:"archiveMovesTasksToPrimary"`
			MessageReplies             bool `json:"messageReplies"`
			GoalDiscussionReferences   bool `json:"goalDiscussionReferences"`
			GoalTreeActions            bool `json:"goalTreeActions,omitempty"`
			TaskArchiveActions         bool `json:"taskArchiveActions,omitempty"`
			ScheduledTaskDirectory     bool `json:"scheduledTaskDirectory,omitempty"`
			MessageActions             bool `json:"messageActions,omitempty"`
			PinnedSideChatOrder        bool `json:"pinnedSideChatOrder,omitempty"`
			TargetedWorkInputs         bool `json:"targetedWorkInputs,omitempty"`
			ActivityFeed               bool `json:"activityFeed,omitempty"`
		}{WorkspaceFiles: a.workspaceFS != nil, ArchiveMovesTasksToPrimary: true, MessageReplies: true, GoalDiscussionReferences: true,
			GoalTreeActions: goalTreeActions, TaskArchiveActions: taskArchiveActions, ScheduledTaskDirectory: scheduledTaskDirectory,
			MessageActions: messageActions, PinnedSideChatOrder: pinnedSideChatOrder, TargetedWorkInputs: targetedWorkInputs, ActivityFeed: activityFeed})
	})
	if pinnedSideChatOrder {
		mux.HandleFunc("PATCH /api/v1/sessions/{id}/pin-position", func(w http.ResponseWriter, r *http.Request) {
			id := r.PathValue("id")
			var position chatdata.SideChatPinPosition
			if !validID(w, id) || !readJSON(w, r, &position) {
				return
			}
			anchor, _, err := position.Anchor(id)
			if err != nil {
				a.failSessionChange(w, r, err)
				return
			}
			if !validID(w, anchor) {
				return
			}
			if err := pins.MovePinnedSideChat(r.Context(), id, position); err != nil {
				a.failSessionChange(w, r, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("POST /api/v1/sessions/{id}/first-message", func(w http.ResponseWriter, r *http.Request) {
		var input struct {
			ReplyTo         replyTarget          `json:"replyTo,omitzero"`
			StickerID       string               `json:"stickerId,omitempty"`
			RequestID       string               `json:"requestId"`
			Text            string               `json:"text"`
			Attachments     []string             `json:"attachments"`
			Model           string               `json:"model"`
			Mode            chatdata.SessionMode `json:"mode"`
			SourceSessionID string               `json:"sourceSessionId"`
			SourceMessageID string               `json:"sourceMessageId"`
		}
		id := r.PathValue("id")
		if !readJSON(w, r, &input) || !validID(w, id) || !validID(w, input.RequestID) {
			return
		}
		for _, sourceID := range []string{input.SourceSessionID, input.SourceMessageID} {
			if sourceID != "" && !validID(w, sourceID) {
				return
			}
		}
		if input.ReplyTo.problem != "" {
			writeError(w, http.StatusBadRequest, input.ReplyTo.problem)
			return
		}
		if !validMessageContent(input.Text, input.Attachments, input.StickerID) {
			writeError(w, http.StatusBadRequest, "invalid message text or attachments")
			return
		}
		installation, ok := a.messageInstallation(w, r)
		if !ok {
			return
		}
		model := a.modelRequest(input.Model)
		submission := workdata.Submission{ID: input.RequestID, SessionID: id, Kind: workdata.KindChat, Text: input.Text,
			ReplyTo: input.ReplyTo.input(), StickerID: input.StickerID, Attachments: input.Attachments, ModelRequest: &model, DeviceBinding: workdata.DeviceBinding{InstallationID: installation}}
		result, err := store.StartSideChat(r.Context(), chatdata.SessionInput{ID: id, Mode: input.Mode,
			SourceSessionID: input.SourceSessionID, SourceMessageID: input.SourceMessageID}, submission)
		if err != nil {
			a.failSessionChange(w, r, err)
			return
		}
		writeJSON(w, http.StatusAccepted, result)
	})
	mux.HandleFunc("PATCH /api/v1/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		var fields map[string]json.RawMessage
		if !validID(w, id) || !readJSON(w, r, &fields) {
			return
		}
		// Count supplied keys before decoding so a null flag cannot be hidden
		// alongside an otherwise valid title.
		var input chatdata.SessionChange
		for key := range fields {
			if key != "title" && key != "pinned" && key != "archived" {
				delete(fields, key)
			}
		}
		if len(fields) != 1 {
			writeError(w, http.StatusBadRequest, "请仅提交一项会话修改。")
			return
		}
		targets := map[string]any{"title": &input.Title, "pinned": &input.Pinned, "archived": &input.Archived}
		for field, value := range fields {
			if targets[field] == nil || json.Unmarshal(value, targets[field]) != nil {
				writeError(w, http.StatusBadRequest, "会话字段或类型无效。")
				return
			}
		}
		result, err := store.ChangeSession(r.Context(), id, input)
		if err != nil {
			a.failSessionChange(w, r, err)
			return
		}
		a.writeSession(w, r, http.StatusOK, &result, &result)
	})
	mux.HandleFunc("DELETE /api/v1/sessions/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !validID(w, id) {
			return
		}
		if r.ContentLength != 0 {
			writeError(w, http.StatusBadRequest, "删除会话无需请求正文。")
			return
		}
		if err := store.DeleteSession(r.Context(), id); err != nil {
			a.failSessionChange(w, r, err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("GET /api/v1/sessions/events", func(w http.ResponseWriter, r *http.Request) {
		read := func(ctx context.Context, after int64) ([]chatdata.SessionEvent, error) {
			list, err := store.SessionInventoryEvents(ctx, after)
			if err != nil {
				return nil, err
			}
			b := appBatch{}
			for i := range list {
				if list[i].Kind == chatdata.SessionApp {
					b.addSession(list[i].SessionID, &list[i].Icon, &list[i].Page)
				}
			}
			return list, a.resolveApps(ctx, b)
		}
		streamEvents(a.httpCore, w, r, "session.changed", nil, read, func(e chatdata.SessionEvent) int64 { return e.Revision })
	})
}

func (a *conversationRoutes) failSessionChange(w http.ResponseWriter, r *http.Request, err error) {
	code, reason := "session_dependency", err.Error()
	switch {
	case errors.Is(err, chatdata.ErrSessionBusy):
		code = "session_busy"
	case errors.Is(err, chatdata.ErrPrimarySessionProtected):
		code = "primary_protected"
	case errors.Is(err, chatdata.ErrSessionDependency), errors.Is(err, chatdata.ErrPrimaryRequiredForTasks):
	case errors.Is(err, recorderr.ErrConflict):
		switch r.Pattern {
		case "PATCH /api/v1/sessions/{id}/pin-position":
			reason = "旁聊置顶状态已变化，请刷新列表并确认两个旁聊都已置顶。"
		case "PATCH /api/v1/sessions/{id}":
			reason = "已归档的旁聊无法置顶，请先恢复旁聊。"
		case "PUT /api/v1/sessions/primary":
			code, reason = "primary_protected", "主聊状态异常，请先检查主聊设置。"
		default:
			reason = "会话或请求标识已被使用，请核对原请求或使用新标识。"
		}
	default:
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusConflict, map[string]string{"error": reason, "code": code})
}
