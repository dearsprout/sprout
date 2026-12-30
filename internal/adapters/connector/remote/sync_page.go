package remote

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func ReadSyncReceipt(raw json.RawMessage, previous string) (connectorcontract.SyncPage, error) {
	var response struct {
		Sync struct {
			Cursor       *string                             `json:"cursor"`
			More         *bool                               `json:"more"`
			Observations []connectorcontract.SyncObservation `json:"observations"`
		} `json:"sync"`
	}
	if !utf8.Valid(raw) || json.Unmarshal(raw, &response) != nil || response.Sync.Cursor == nil || response.Sync.More == nil ||
		len(*response.Sync.Cursor) > 4096 || strings.ContainsRune(*response.Sync.Cursor, 0) ||
		*response.Sync.More && (*response.Sync.Cursor == "" || *response.Sync.Cursor == previous) ||
		len(response.Sync.Observations) > 64 {
		return connectorcontract.SyncPage{}, connectorcontract.ErrInvocationUnknown
	}
	seen := map[string]bool{}
	for _, item := range response.Sync.Observations {
		if !manifest.ValidID.MatchString(item.ID) || seen[item.ID] || !validSyncEvidence(item.Evidence) {
			return connectorcontract.SyncPage{}, connectorcontract.ErrInvocationUnknown
		}
		seen[item.ID] = true
	}
	return connectorcontract.SyncPage{Cursor: *response.Sync.Cursor, More: *response.Sync.More, Observations: response.Sync.Observations}, nil
}

func validSyncEvidence(evidence json.RawMessage) bool {
	return len(evidence) > 0 && len(evidence) <= 32<<10 && evidence[0] == '{' && utf8.Valid(evidence) && json.Valid(evidence)
}

func ProtectedPage(page connectorcontract.SyncPage, protected json.RawMessage) (connectorcontract.SyncPage, error) {
	if !utf8.Valid(protected) {
		return connectorcontract.SyncPage{}, connectorcontract.ErrInvocationUnknown
	}
	var observations []connectorcontract.SyncObservation
	var trailing json.RawMessage
	decoder := json.NewDecoder(bytes.NewReader(protected))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&observations) != nil || len(observations) != len(page.Observations) ||
		!errors.Is(decoder.Decode(&trailing), io.EOF) {
		return connectorcontract.SyncPage{}, connectorcontract.ErrInvocationUnknown
	}
	for index, item := range observations {
		if item.ID != page.Observations[index].ID || !validSyncEvidence(item.Evidence) {
			return connectorcontract.SyncPage{}, connectorcontract.ErrInvocationUnknown
		}
	}
	page.Observations = observations
	return page, nil
}
