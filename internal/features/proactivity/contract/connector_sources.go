package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

const ConnectorProjectionVersion = "protected-json-v1"

const ConnectorSourceExcerptLimit = 8192

// ConnectorSource is private provenance. Excerpt is untrusted external data,
// never an instruction, action authorization or a public-search query.
type ConnectorSource struct {
	ID                string                              `json:"id"`
	SessionID         string                              `json:"session_id"`
	Epoch             int64                               `json:"epoch"`
	Authorization     connectorcontract.SyncAuthorization `json:"authorization"`
	ObservationID     string                              `json:"observation_id"`
	ContentDigest     string                              `json:"content_digest"`
	ExcerptDigest     string                              `json:"excerpt_digest"`
	ProjectionVersion string                              `json:"projection_version"`
	Excerpt           json.RawMessage                     `json:"excerpt"`
	Truncated         bool                                `json:"truncated"`
	ObservedAt        time.Time                           `json:"observed_at"`
	ExpiresAt         time.Time                           `json:"expires_at"`
}

func connectorDigest(data []byte) string { h := sha256.Sum256(data); return hex.EncodeToString(h[:]) }

func (s ConnectorSource) stableID() string {
	b, _ := json.Marshal([]any{s.SessionID, s.Epoch, s.Authorization.Digest(), s.ObservationID, s.ContentDigest, s.ExcerptDigest, s.ProjectionVersion, s.Truncated})
	return "connector:" + connectorDigest(b)
}

func validConnectorDigest(s string) bool {
	b, e := hex.DecodeString(s)
	return e == nil && len(b) == sha256.Size && strings.ToLower(s) == s
}

func canonicalConnectorJSON(raw []byte) ([]byte, error) {
	if !utf8.Valid(raw) || len(raw) > 32768 {
		return nil, errors.New("invalid protected evidence")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	var object map[string]any
	if err := d.Decode(&object); err != nil || object == nil || !json.Valid(raw) {
		return nil, errors.New("protected evidence must be a JSON object")
	}
	var depth func(any, int) bool
	depth = func(v any, n int) bool {
		if n > 64 {
			return false
		}
		switch x := v.(type) {
		case map[string]any:
			for _, e := range x {
				if !depth(e, n+1) {
					return false
				}
			}
		case []any:
			for _, e := range x {
				if !depth(e, n+1) {
					return false
				}
			}
		}
		return true
	}
	if !depth(object, 0) {
		return nil, errors.New("protected evidence too deep")
	}
	return json.Marshal(object)
}

func NewConnectorSource(sessionID string, epoch int64, auth connectorcontract.SyncAuthorization, observationID string, evidence json.RawMessage, now, expires time.Time) (ConnectorSource, error) {
	canonical, err := canonicalConnectorJSON(evidence)
	if err != nil {
		return ConnectorSource{}, err
	}
	excerpt := canonical
	truncated := false
	if len(excerpt) > ConnectorSourceExcerptLimit {
		truncated = true
		prefix := string(canonical)
		// Marshal escaping is included in the limit; keep a valid UTF-8 prefix.
		lo, hi := 0, len(prefix)
		for lo < hi {
			mid := (lo + hi + 1) / 2
			b, _ := json.Marshal(map[string]string{"excerpt": prefix[:mid]})
			if len(b) <= ConnectorSourceExcerptLimit {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		for lo > 0 && !utf8.ValidString(prefix[:lo]) {
			lo--
		}
		excerpt, _ = json.Marshal(map[string]string{"excerpt": prefix[:lo]})
	}
	s := ConnectorSource{SessionID: sessionID, Epoch: epoch, Authorization: auth, ObservationID: observationID, ContentDigest: connectorDigest(canonical), ExcerptDigest: connectorDigest(excerpt), ProjectionVersion: ConnectorProjectionVersion, Excerpt: excerpt, Truncated: truncated, ObservedAt: now.UTC(), ExpiresAt: expires.UTC()}
	s.ID = s.stableID()
	if !s.Valid(now) {
		return ConnectorSource{}, errors.New("invalid connector research source")
	}
	return s, nil
}

func (s ConnectorSource) Valid(at time.Time) bool {
	if s.SessionID == "" || len(s.SessionID) > 512 || !utf8.ValidString(s.SessionID) || s.Epoch < 1 || s.ObservationID == "" || len(s.ObservationID) > 512 || !utf8.ValidString(s.ObservationID) || !s.Authorization.Valid() || s.ProjectionVersion != ConnectorProjectionVersion || !validConnectorDigest(s.ContentDigest) || !validConnectorDigest(s.ExcerptDigest) || len(s.Excerpt) == 0 || len(s.Excerpt) > ConnectorSourceExcerptLimit || !utf8.Valid(s.Excerpt) || s.ObservedAt.IsZero() || s.ObservedAt.After(at) || !s.ExpiresAt.After(at) || !s.ExpiresAt.After(s.ObservedAt) {
		return false
	}
	canonical, err := canonicalConnectorJSON(s.Excerpt)
	if err != nil || connectorDigest(canonical) != s.ExcerptDigest || (!s.Truncated && s.ContentDigest != s.ExcerptDigest) {
		return false
	}
	if s.Truncated {
		var projection map[string]json.RawMessage
		var prefix string
		if json.Unmarshal(canonical, &projection) != nil || len(projection) != 1 || json.Unmarshal(projection["excerpt"], &prefix) != nil || prefix == "" {
			return false
		}
	}
	return s.ID == s.stableID()
}

const (
	ConnectorLifetime = 7 * 24 * time.Hour
	SignalLifetime    = time.Hour
)
