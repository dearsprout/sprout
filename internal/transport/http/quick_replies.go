package http

import (
	"net/http"
)

func (a *conversationRoutes) chooseQuickReply(w http.ResponseWriter, r *http.Request) {
	sessionID, messageID := r.PathValue("id"), r.PathValue("message")
	if !validID(w, sessionID) || !validID(w, messageID) {
		return
	}
	var input struct {
		ChoiceID string `json:"choiceId"`
		Model    string `json:"model"`
	}
	if !readJSON(w, r, &input) || !validID(w, input.ChoiceID) {
		return
	}
	installationID, ok := a.messageInstallation(w, r)
	if !ok {
		return
	}
	work, err := a.store.ChooseQuickReply(r.Context(), sessionID, messageID, input.ChoiceID, installationID, a.modelRequest(input.Model))
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusAccepted, work)
}
