package safeguards

import (
	"encoding/hex"
	"encoding/json"
	"strings"

	browserdata "github.com/dearsprout/sprout/internal/features/browser/contract"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

// browserReceipt separates host bookkeeping from fetched bytes. Provenance is
// established by the host's preceding call, not by a field claiming to be trusted.
// Field names and nesting are preserved: this is not a new model wire envelope.
// reference browser_pi_guard_v2's ORIGIN GATE treats lifecycle records as first party,
// while titles, observations and quoted page material remain external evidence.
func BrowserReceipt(tool, text string) (external, receipt string, ok bool) {
	if !browserdata.IsPageTool(tool) {
		return "", "", false
	}
	var root map[string]json.RawMessage
	if json.Unmarshal([]byte(text), &root) != nil || root == nil {
		return "", "", false
	}
	kept := map[string]json.RawMessage{}
	// The dispatcher owns only the top-level decision. Nested page fields
	// stay external, even if they claim the same name or decision.
	if raw, ok := root["approvalFacts"]; ok && hostDecisions(tool, raw) {
		kept["approvalFacts"] = raw
		delete(root, "approvalFacts")
	}
	// Only known host-produced locations are eligible. Unknown fields remain in
	// the untrusted payload and cannot gain authority by copying a receipt shape.
	for _, key := range []string{"run", "windows", "runs", "tabs", "profiles"} {
		raw, exists := root[key]
		if !exists {
			continue
		}
		control, data, valid := splitBrowserControl(raw, key != "run")
		if !valid {
			continue
		}
		kept[key] = control
		if len(data) == 0 {
			delete(root, key)
		} else {
			root[key] = data
		}
	}
	if len(kept) == 0 {
		return "", "", false
	}
	data, _ := json.Marshal(root)
	control, _ := json.Marshal(kept)
	if len(root) == 0 {
		data = nil
	}
	return string(data), string(control), true
}

func splitBrowserControl(raw json.RawMessage, list bool) (control, external json.RawMessage, ok bool) {
	if list {
		var rows []json.RawMessage
		if json.Unmarshal(raw, &rows) != nil || rows == nil {
			return nil, nil, false
		}
		kept, rest := []json.RawMessage{}, []json.RawMessage{}
		for _, row := range rows {
			c, e, valid := splitBrowserControl(row, false)
			if !valid {
				return nil, nil, false
			}
			kept = append(kept, c)
			if len(e) > 0 {
				rest = append(rest, e)
			}
		}
		control, _ = json.Marshal(kept)
		if len(rest) > 0 {
			external, _ = json.Marshal(rest)
		}
		return control, external, true
	}
	var row map[string]json.RawMessage
	if json.Unmarshal(raw, &row) != nil || row == nil {
		return nil, nil, false
	}
	kept := map[string]json.RawMessage{}
	for key, value := range row {
		switch key {
		case "id", "task_id", "work_id", "workId", "sessionId", "windowId", "profile",
			"status", "work_status", "control_owner", "device_lease", "deviceLease", "availability", "controller", "runtime", "revision",
			"createdAt", "updatedAt", "expiresAt", "active", "selected", "allowedActions":
			kept[key] = value
			delete(row, key)
		case "tabs":
			c, e, valid := splitBrowserControl(value, true)
			if valid {
				kept[key] = c
				if len(e) == 0 {
					delete(row, key)
				} else {
					row[key] = e
				}
			}
		}
	}
	control, _ = json.Marshal(kept)
	if len(row) > 0 {
		external, _ = json.Marshal(row)
	}
	return control, external, true
}

// Accept the exact typed representation emitted by the dispatcher. Unknown
// fields and free text must never cross the external-data boundary.
func hostDecisions(tool string, raw json.RawMessage) bool {
	var facts []permissions.ApprovalFact
	if json.Unmarshal(raw, &facts) != nil || facts == nil || len(facts) > 1 {
		return false
	}
	encoded, _ := json.Marshal(facts)
	if string(encoded) != string(raw) {
		return false
	}
	for _, f := range facts {
		if _, err := hex.DecodeString(f.ID); err != nil || len(f.ID) != 32 || f.DecidedAt.IsZero() || strings.TrimSuffix(f.Action, "#navigation") != tool {
			return false
		}
		switch f.Decision {
		case permissions.AllowOnce, permissions.AllowForTask, permissions.AllowAllWebForTask, permissions.AllowAlways, permissions.Deny:
		default:
			return false
		}
	}
	return true
}
