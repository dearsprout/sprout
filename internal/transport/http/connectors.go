package http

import (
	connectorcontract "github.com/dearsprout/sprout/internal/features/connectors/api"

	"errors"
	"net/http"
	"net/url"
	"slices"
)

func (a *connectorRoutes) listConnectors(w http.ResponseWriter, r *http.Request) {
	ticket := a.connectorReadTicket()
	rows, err := a.connectors.List(r.Context())
	if err == nil {
		for _, row := range rows {
			a.observeConnectorEntry(ticket, row)
		}
	}
	a.writeConnectorResponse(w, r, rows, err)
}

func (a *connectorRoutes) getConnector(w http.ResponseWriter, r *http.Request) {
	ticket := a.connectorReadTicket()
	row, err := a.connectors.Get(r.Context(), r.PathValue("id"))
	if err == nil {
		a.observeConnectorEntry(ticket, row)
	}
	a.writeConnectorResponse(w, r, row, err)
}

func (a *connectorRoutes) installConnector(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.URL.RawQuery != "" {
		writeError(w, 400, "安装参数无效")
		return
	}
	if r.ContentLength != 0 && !readStrictJSON(w, r, &struct{}{}) {
		return
	}
	entry, pending, err := a.connectors.Install(r.Context(), r.PathValue("id"), a.connectorUpdates.publish)
	if err != nil {
		a.writeConnectorResponse(w, r, nil, err)
		return
	}
	if pending {
		writeJSON(w, http.StatusAccepted, entry)
		return
	}
	writeJSON(w, http.StatusOK, entry)
}

func (a *connectorRoutes) listConnectorAccounts(w http.ResponseWriter, r *http.Request) {
	ticket := a.connectorReadTicket()
	id := r.PathValue("id")
	rows, known, err := a.connectors.AccountSnapshot(r.Context(), id)
	if ticket != 0 && err == nil && known {
		a.connectorUpdates.observe(ticket, connectorObservationKey{connector: id, kind: "accounts"}, rows)
	}
	a.writeConnectorResponse(w, r, rows, err)
}

func (a *connectorRoutes) connectorScopeStatus(w http.ResponseWriter, r *http.Request) {
	query, err := url.ParseQuery(r.URL.RawQuery)
	if err != nil {
		writeError(w, http.StatusBadRequest, "invalid connector query")
		return
	}
	account := ""
	if ids, ok := query["accountId"]; ok {
		if len(ids) != 1 || ids[0] == "" {
			writeError(w, http.StatusBadRequest, "accountId must identify one linked account")
			return
		}
		account = ids[0]
	}
	ticket := a.connectorReadTicket()
	id, method := r.PathValue("id"), r.PathValue("method")
	status, err := a.connectors.ScopeStatus(r.Context(), id, method, account)
	if ticket != 0 && err == nil && (status.Status == connectorcontract.Granted || status.Status == connectorcontract.Missing) &&
		(account == "" || account == status.AccountID) {
		required := slices.Clone(status.RequiredScopes)
		slices.Sort(required)
		var granted []string
		if status.GrantedScopes != nil && len(*status.GrantedScopes) > 0 {
			granted = slices.Clone(*status.GrantedScopes)
			slices.Sort(granted)
		}
		a.connectorUpdates.observe(ticket, connectorObservationKey{connector: id, kind: "scope", method: method, account: status.AccountID}, struct {
			Status   connectorcontract.AccessState
			Required []string
			Granted  []string
		}{status.Status, required, granted})
	}
	a.writeConnectorResponse(w, r, status, err)
}

func (a *connectorRoutes) connectorConnectInfo(w http.ResponseWriter, r *http.Request) {
	info, err := a.connectors.ConnectInfo(r.Context(), r.PathValue("id"))
	a.writeConnectorResponse(w, r, info, err)
}

func (a *connectorRoutes) connectorScopeLink(w http.ResponseWriter, r *http.Request) {
	var input struct {
		AccountID string `json:"accountId"`
	}
	if !readStrictJSON(w, r, &input) {
		return
	}
	info, err := a.connectors.ScopeLink(r.Context(), r.PathValue("id"), r.PathValue("method"), input.AccountID)
	a.writeConnectorResponse(w, r, info, err)
}

func (a *connectorRoutes) connectorReconnect(w http.ResponseWriter, r *http.Request) {
	var input struct{}
	if !readStrictJSON(w, r, &input) {
		return
	}
	info, err := a.connectors.Reconnect(r.Context(), r.PathValue("id"), r.PathValue("accountId"))
	a.writeConnectorResponse(w, r, info, err)
}

func (a *connectorRoutes) writeConnectorResponse(w http.ResponseWriter, r *http.Request, value any, err error) {
	switch {
	case err == nil:
		writeJSON(w, http.StatusOK, value)
	case errors.Is(err, connectorcontract.ErrNotFound), errors.Is(err, connectorcontract.ErrNoIPhone):
		writeError(w, http.StatusNotFound, connectorcontract.ErrNotFound.Error())
	case errors.Is(err, connectorcontract.ErrUnavailable):
		writeError(w, http.StatusServiceUnavailable, connectorcontract.ErrUnavailable.Error())
	case errors.Is(err, connectorcontract.ErrApprovalRequired):
		writeError(w, http.StatusConflict, "approval_required")
	default:
		a.fail(w, r, err)
	}
}

func (a *connectorRoutes) getConnectorIcon(w http.ResponseWriter, r *http.Request) {
	data, mediaType, err := a.connectors.Icon(r.PathValue("id"), r.URL.Query().Get("appearance") == "dark")
	if err != nil {
		a.writeConnectorResponse(w, r, nil, err)
		return
	}
	w.Header().Set("Content-Type", mediaType)
	w.Header().Set("Content-Security-Policy", "default-src 'none'; sandbox")
	w.Header().Set("Cross-Origin-Resource-Policy", "same-origin")
	w.Header().Set("Cache-Control", "private, max-age=3600")
	_, _ = w.Write(data)
}
