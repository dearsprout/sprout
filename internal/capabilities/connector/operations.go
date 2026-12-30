package connector

import (
	"encoding/json"
	"errors"
	"slices"
	"time"
)

var (
	ErrPermissionConflict     = errors.New("connector permissions changed; reload before editing")
	ErrPermissionWriteUnknown = errors.New("connector permission change could not be confirmed; reload before editing")
)

type MethodPermissionSnapshot struct {
	Revision string                    `json:"revision"`
	Sections []MethodPermissionSection `json:"sections"`
}

type MethodPermissionSection struct {
	Label  string                  `json:"label,omitempty"`
	Groups []MethodPermissionGroup `json:"groups"`
}

type MethodPermissionGroup struct {
	Label   string             `json:"label,omitempty"`
	Methods []MethodPermission `json:"methods"`
}

type MethodPermission struct {
	Key         string   `json:"key"`
	Label       string   `json:"label,omitempty"`
	Mode        string   `json:"mode"`
	ModeOptions []string `json:"modeOptions"`
	ModeSource  string   `json:"modeSource,omitempty"`
	Restricted  bool     `json:"restricted"`
}

type MethodPermissionChange struct {
	MethodID string `json:"methodId"`
	Mode     string `json:"mode"`
	Revision string `json:"revision"`
}

func (s MethodPermissionSnapshot) Find(key string) (MethodPermission, bool) {
	for _, section := range s.Sections {
		for _, group := range section.Groups {
			for _, method := range group.Methods {
				if method.Key == key {
					return method, true
				}
			}
		}
	}
	return MethodPermission{}, false
}

func (s MethodPermissionSnapshot) HasOverrides() bool {
	for _, section := range s.Sections {
		for _, group := range section.Groups {
			if slices.ContainsFunc(group.Methods, func(row MethodPermission) bool { return row.ModeSource == "user_override" }) {
				return true
			}
		}
	}
	return false
}

func (s MethodPermissionSnapshot) ConfirmsReset(previous MethodPermissionSnapshot) bool {
	if s.HasOverrides() {
		return false
	}
	for _, section := range previous.Sections {
		for _, group := range section.Groups {
			for _, method := range group.Methods {
				if method.ModeSource != "user_override" {
					continue
				}
				current, found := s.Find(method.Key)
				if !found || current.ModeSource != "default" {
					return false
				}
			}
		}
	}
	return true
}

func (s MethodPermissionSnapshot) MethodMode(methodID string) (string, error) {
	return s.InvocationMode(methodID, "", false)
}

// Only a known user ask/deny can fall back to the package declaration.
// An unknown source and a connector restriction are never user overrides.
func (s MethodPermissionSnapshot) InvocationMode(methodID, declared string, ignoreOverrides bool) (string, error) {
	method, found := s.Find(methodID)
	if !found {
		return "", ErrUnavailable
	}
	if method.Restricted {
		return "deny", nil
	}
	if ignoreOverrides && method.ModeSource == "user_override" && (method.Mode == "ask" || method.Mode == "deny") {
		switch declared {
		case "allow", "ask", "deny":
			return declared, nil
		default:
			return "", ErrUnavailable
		}
	}
	return method.Mode, nil
}

type MethodPermissionOwner struct {
	ID        string
	Title     string
	Overrides int
	Editable  bool
}

type MethodPermissionInventory struct {
	Available bool
	Owners    []MethodPermissionOwner
}

type DisconnectResult struct {
	OK           bool   `json:"ok"`
	ID           string `json:"id"`
	Disconnected bool   `json:"disconnected"`
}

type UnlinkResult struct {
	Unlinked bool `json:"unlinked"`
}

type SyncJob struct {
	ConnectorID string `json:"connectorId"`
	AccountID   string `json:"accountId"`
	FetchKind   string `json:"fetchKind"`
	Generation  int64  `json:"generation"`
	Plan        string `json:"plan"`
	Cadence     time.Duration
	Methods     []string
}

type SyncObservation struct {
	ID       string          `json:"id"`
	Evidence json.RawMessage `json:"evidence"`
}

type SyncPage struct {
	Cursor        string
	More          bool
	Observations  []SyncObservation
	Authorization *SyncAuthorization
}
