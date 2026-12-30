package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

// Parse accepts exactly one object and only the implemented report fields.
func Parse(raw string) (Report, error) { return parse(raw, true) }

func parse(raw string, stored bool) (Report, error) {
	if !utf8.ValidString(raw) || len(raw) > 6*MaxSummaryBytes+1024 {
		return Report{}, errors.New("browser report is invalid UTF-8 or too large")
	}
	dec := json.NewDecoder(strings.NewReader(raw))
	opening, err := dec.Token()
	if err != nil || opening != json.Delim('{') {
		return Report{}, errors.New("browser report must be an object")
	}
	fields := make(map[string]json.RawMessage, 5)
	for dec.More() {
		key, err := dec.Token()
		if err != nil {
			return Report{}, errors.New("invalid browser report field")
		}
		name, ok := key.(string)
		if !ok || (name != "status" && name != "summary" && name != "reason" && name != "products" && name != "artifacts" && !(stored && name == "approvalFacts")) {
			return Report{}, errors.New("browser report contains an unsupported field")
		}
		if _, exists := fields[name]; exists {
			return Report{}, errors.New("browser report contains a repeated field")
		}
		var value json.RawMessage
		if err := dec.Decode(&value); err != nil || bytes.Equal(value, []byte("null")) {
			return Report{}, fmt.Errorf("invalid browser report %s", name)
		}
		fields[name] = value

	}
	closing, err := dec.Token()
	if err != nil || closing != json.Delim('}') {
		return Report{}, errors.New("invalid browser report object")
	}
	if _, err := dec.Token(); !errors.Is(err, io.EOF) {
		return Report{}, errors.New("browser report contains trailing data")
	}
	rawFields, _ := json.Marshal(fields)
	var r Report
	decoder := json.NewDecoder(bytes.NewReader(rawFields))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&r); err != nil {
		return Report{}, err
	}
	r.Summary = strings.TrimSpace(r.Summary)
	for _, p := range r.Products {
		if err := p.Validate(); err != nil {
			return Report{}, err
		}
	}
	seen := map[string]bool{}
	for _, id := range r.Artifacts {
		if !ReferenceID.MatchString(id) || seen[id] {
			return Report{}, errors.New("invalid or repeated artifact reference")
		}
		seen[id] = true
	}

	if r.Summary == "" || len(r.Summary) > MaxSummaryBytes || strings.ContainsRune(r.Summary, 0) {
		return Report{}, errors.New("browser report summary must contain 1 to 16384 UTF-8 bytes without NUL")
	}
	_, hasReason := fields["reason"]
	switch r.Status {
	case Completed:
		if hasReason {
			return Report{}, errors.New("completed browser report must omit reason")
		}
	case NeedsInput:
		if !inputReason(r.Reason) {
			return Report{}, errors.New("needs_input browser report requires a supported input reason")
		}
	case Blocked:
		if hasReason && !blockedReason(r.Reason) {
			return Report{}, errors.New("blocked browser report has an unsupported blocked reason")
		}
	default:
		return Report{}, errors.New("browser report status must be completed, needs_input or blocked")
	}
	return r, nil
}

func inputReason(reason string) bool {
	switch reason {
	case "sign_in", "verification", "captcha", "payment", "missing_info", "decision", "other":
		return true
	}
	return false
}

func blockedReason(reason string) bool {
	switch reason {
	case "automation_blocked", "agent_not_allowed", "captcha", "access_limited", "site_error", "unavailable", "result_unverified",
		"sold_out", "not_published", "ineligible", "sign_in", "approval_denied", "account_not_connected", "browser_error", "declined":
		return true
	}
	return false
}
