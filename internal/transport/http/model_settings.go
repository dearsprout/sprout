package http

import (
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"

	recorderr "github.com/dearsprout/sprout/internal/shared/record"

	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
)

func (a *modelRoutes) registerModelSettings(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/v1/models/settings", a.getModelSettings)
	mux.HandleFunc("GET /api/v1/models/local-speech", a.getLocalSpeech)
	mux.HandleFunc("PUT /api/v1/models/local-speech/vocabulary", a.setLocalVocabulary)
	mux.HandleFunc("POST /api/v1/models/local-speech/retry", a.retryLocalSpeech)
	mux.HandleFunc("DELETE /api/v1/models/local-speech", a.deleteLocalSpeech)
	mux.HandleFunc("POST /api/v1/models/refresh", a.getModelSettings)
	mux.HandleFunc("GET /api/v1/models/runtimes/{name}", a.getRuntimeModel)
	mux.HandleFunc("PATCH /api/v1/models/roles/{role}", a.setModelSetting)
	mux.HandleFunc("POST /api/v1/onboarding/models", a.onboardModels)
	mux.HandleFunc("POST /api/v1/models/accounts", a.createModelAccount)
	mux.HandleFunc("PUT /api/v1/models/accounts/{id}/key", a.replaceModelKey)
	mux.HandleFunc("DELETE /api/v1/models/accounts/{id}", a.deleteModelAccount)
	mux.HandleFunc("GET /api/v1/models/accounts/{id}/quota", a.modelQuota)
	mux.HandleFunc("GET /api/v1/models/usage", a.modelUsage)
}

func (a *modelRoutes) getModelSettings(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	read := a.modelSettings.Snapshot
	switch r.URL.Query().Get("runtimes") {
	case "1":
		read = a.modelSettings.RuntimeSnapshot
	case "":
	default:
		writeError(w, 400, "模型设置参数无效")
		return
	}
	snapshot, err := read(r.Context(), r.Method == http.MethodPost)
	if err != nil {
		modelError(w, err)
		return
	}
	snapshot.Vendors = slices.Clone(snapshot.Vendors)
	for i, vendor := range snapshot.Vendors {
		snapshot.Vendors[i].Roles = nonnil(vendor.Roles)
	}
	writeJSON(w, http.StatusOK, snapshot)
}
func (a *modelRoutes) getRuntimeModel(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	m, err := a.modelSettings.RuntimeModel(r.Context(), r.PathValue("name"), r.URL.Query().Get("modelId"))
	if err != nil {
		modelError(w, err)
		return
	}
	writeJSON(w, 200, m)
}

func (a *modelRoutes) setModelSetting(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Revision   *int64          `json:"revision"`
		Assignment *data.Selection `json:"assignment,omitempty"`
		ProviderID string          `json:"providerId,omitempty"`
		ModelID    string          `json:"modelId,omitempty"`
	}
	if status, _ := decodeJSON(w, r, &input); status != 0 {
		writeError(w, status, "模型设置参数无效")
		return
	}
	if input.Revision == nil || *input.Revision < 0 {
		writeError(w, http.StatusBadRequest, "请提供有效版本")
		return
	}
	role := data.Role(r.PathValue("role"))
	if input.Assignment != nil {
		if input.ProviderID != "" || input.ModelID != "" {
			writeError(w, http.StatusBadRequest, "模型设置参数无效")
			return
		}
		snapshot, err := a.modelSettings.Assign(r.Context(), *input.Revision, role, *input.Assignment)
		if err != nil {
			modelError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, snapshot)
		return
	}
	if strings.TrimSpace(input.ProviderID) == "" || strings.TrimSpace(input.ModelID) == "" {
		writeError(w, http.StatusBadRequest, "请提供版本、连接和模型 ID")
		return
	}
	snapshot, err := a.modelSettings.Set(r.Context(), role, input.ProviderID, input.ModelID, *input.Revision)
	if err != nil {
		modelError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}

func modelError(w http.ResponseWriter, err error) {
	var reason data.RuntimeError
	switch {
	case errors.As(err, &reason):
		body := HTTPError{Code: string(reason), Error: errorText(string(reason))}
		if reason == data.UnknownModel || reason == data.UnsupportedThinking {
			writeJSON(w, http.StatusBadRequest, body)
		} else {
			writeJSON(w, http.StatusUnprocessableEntity, body)
		}
	case errors.Is(err, data.ErrLocalInUse):
		writeJSON(w, 422, map[string]string{"code": "local_speech_in_use", "error": data.ErrLocalInUse.Error()})
	case errors.Is(err, data.ErrLocalUnsupported):
		writeJSON(w, 422, map[string]string{"code": "local_speech_unsupported", "error": data.ErrLocalUnsupported.Error()})
	case errors.Is(err, data.ErrInUse):
		writeJSON(w, 422, map[string]string{"code": "account_in_use", "error": err.Error()})
	case errors.Is(err, data.ErrInvalidKey):
		writeJSON(w, 422, map[string]string{"code": "invalid_key", "error": data.ErrInvalidKey.Error()})
	case errors.Is(err, modelsettings.ErrUnavailable):
		writeError(w, 422, "当前配置不可编辑或连接不可用")
	case errors.Is(err, data.ErrDirectoryUnavailable):
		writeError(w, 400, data.ErrDirectoryUnavailable.Error())
	case errors.Is(err, recorderr.ErrInvalid):
		writeError(w, 400, "参数无效或模型配置未通过校验")
	case errors.Is(err, recorderr.ErrNotFound):
		writeError(w, 404, "找不到指定的账号、厂商、连接或岗位")
	case errors.Is(err, recorderr.ErrConflict):
		writeError(w, 409, "revision_conflict")
	default:
		writeError(w, 500, "模型设置操作失败")
	}
}

func (a *modelRoutes) createModelAccount(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Revision *int64 `json:"revision"`
		data.NewAccount
	}
	if status, _ := decodeStrictJSON(w, r, &in); status != 0 || in.Revision == nil || *in.Revision < 0 || in.VendorID == "" {
		writeError(w, 400, "请提供有效的版本和提供商参数")
		return
	}
	result, err := a.modelSettings.Create(r.Context(), *in.Revision, in.NewAccount)
	if err != nil {
		modelError(w, err)
		return
	}
	writeJSON(w, 201, result)
}

func (a *modelRoutes) replaceModelKey(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Revision *int64 `json:"revision"`
		APIKey   string `json:"apiKey"`
	}
	if status, _ := decodeStrictJSON(w, r, &in); status != 0 || in.Revision == nil || *in.Revision < 0 || in.APIKey == "" {
		writeError(w, 400, "请提供版本和新密钥")
		return
	}
	result, err := a.modelSettings.ReplaceKey(r.Context(), *in.Revision, r.PathValue("id"), in.APIKey)
	if err != nil {
		modelError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (a *modelRoutes) deleteModelAccount(w http.ResponseWriter, r *http.Request) {
	rev, err := strconv.ParseInt(r.URL.Query().Get("revision"), 10, 64)
	if err != nil || rev < 0 {
		writeError(w, 400, "请提供有效版本")
		return
	}
	snap, err := a.modelSettings.Delete(r.Context(), rev, r.PathValue("id"))
	if err != nil {
		modelError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"settings": snap})
}

func (a *modelRoutes) modelQuota(w http.ResponseWriter, r *http.Request) {
	refresh := r.URL.Query().Get("refresh")
	if refresh != "" && refresh != "1" {
		writeError(w, 400, "刷新参数无效")
		return
	}
	result, err := a.modelSettings.Quota(r.Context(), r.PathValue("id"), refresh == "1")
	if err != nil {
		modelError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (a *modelRoutes) modelUsage(w http.ResponseWriter, r *http.Request) {
	days, err := strconv.Atoi(r.URL.Query().Get("days"))
	if err != nil {
		writeError(w, 400, "统计天数应为 7 或 30")
		return
	}
	result, err := a.modelSettings.Usage(r.Context(), days)
	if err != nil {
		modelError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func (a *modelRoutes) onboardModels(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	var input struct {
		Revision *int64 `json:"revision"`
		Runtime  string `json:"runtime"`
	}
	if status, _ := decodeJSON(w, r, &input); status != 0 || input.Revision == nil || *input.Revision < 0 || input.Runtime == "" {
		writeError(w, 400, "模型设置参数无效")
		return
	}
	snapshot, err := a.modelSettings.Onboard(r.Context(), *input.Revision, input.Runtime)
	if err != nil {
		modelError(w, err)
		return
	}
	writeJSON(w, http.StatusOK, snapshot)
}
