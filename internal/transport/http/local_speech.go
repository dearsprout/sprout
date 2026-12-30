package http

import (
	"net/http"
	"strconv"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

func (a *modelRoutes) getLocalSpeech(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, 200, a.modelSettings.LocalSpeech())
}

func (a *modelRoutes) setLocalVocabulary(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Revision   *int64   `json:"revision"`
		Vocabulary []string `json:"vocabulary"`
	}
	if status, _ := decodeJSON(w, r, &input); status != 0 || input.Vocabulary == nil {
		writeError(w, 400, "请提供有效的词表")
		return
	}
	a.changeLocalSpeech(w, r, input.Revision, data.LocalChange{Vocabulary: input.Vocabulary})
}

func (a *modelRoutes) retryLocalSpeech(w http.ResponseWriter, r *http.Request) {
	var input struct {
		Revision *int64 `json:"revision"`
	}
	if status, _ := decodeJSON(w, r, &input); status != 0 {
		writeError(w, status, "模型设置参数无效")
		return
	}
	a.changeLocalSpeech(w, r, input.Revision, data.LocalChange{Retry: true})
}

func (a *modelRoutes) deleteLocalSpeech(w http.ResponseWriter, r *http.Request) {
	rev, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	if err != nil {
		writeError(w, 400, "请提供有效版本")
		return
	}
	a.changeLocalSpeech(w, r, &rev, data.LocalChange{Remove: true})
}

func (a *modelRoutes) changeLocalSpeech(w http.ResponseWriter, r *http.Request, revision *int64, change data.LocalChange) {
	w.Header().Set("Cache-Control", "no-store")
	if revision == nil || *revision < 0 {
		writeError(w, 400, "请提供有效版本")
		return
	}
	status, err := a.modelSettings.ChangeLocalSpeech(r.Context(), *revision, change)
	if err != nil {
		modelError(w, err)
		return
	}
	writeJSON(w, 200, status)
}
