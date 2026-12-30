package policy

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	contract "github.com/dearsprout/sprout/internal/security/review"
	"strings"
)

func invalidResult(purpose, stage, field, rule, raw string) error {
	digest := sha256.Sum256([]byte(raw))
	return &contract.Error{Purpose: purpose, Reason: "invalid_result", Detail: &contract.ResultFailure{
		Stage: stage, Field: field, Rule: rule, OutputSHA256: hex.EncodeToString(digest[:]), OutputBytes: len(raw),
	}}
}

// Never include decoder error text: unknown field names and malformed values
// are supplied by the model and may contain private source content.
func jsonFailureRule(err error) string {
	var mismatch *json.UnmarshalTypeError
	if errors.As(err, &mismatch) {
		return "wrong_json_type"
	}
	if strings.HasPrefix(err.Error(), "json: unknown field ") {
		return "unknown_field"
	}
	if err.Error() == "duplicate key" {
		return "duplicate_key"
	}
	return "invalid_json"
}
