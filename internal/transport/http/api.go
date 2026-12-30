package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

const maxBody = 1 << 20

func writeJSON(w http.ResponseWriter, code int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(wireLists(value))
}

func nonnil[T any](values []T) []T {
	if values == nil {
		return []T{}
	}
	return values
}

func readJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	return readBody(w, r, into, false)
}

// A misspelled restriction on a grant, credential or destructive action must
// never look like a successful update.
func readStrictJSON(w http.ResponseWriter, r *http.Request, into any) bool {
	return readBody(w, r, into, true)
}
func readBody(w http.ResponseWriter, r *http.Request, into any, strict bool) bool {
	status, message := decodeBody(w, r, into, maxBody, strict)
	if status != 0 {
		writeError(w, status, message)
		return false
	}
	return true
}

func decodeJSON(w http.ResponseWriter, r *http.Request, into any) (status int, message string) {
	return decodeBody(w, r, into, maxBody, false)
}
func decodeStrictJSON(w http.ResponseWriter, r *http.Request, into any) (int, string) {
	return decodeBody(w, r, into, maxBody, true)
}

func decodeJSONLimit(w http.ResponseWriter, r *http.Request, into any, limitBytes int64) (int, string) {
	return decodeBody(w, r, into, limitBytes, false)
}
func decodeBody(w http.ResponseWriter, r *http.Request, into any, limitBytes int64, strict bool) (int, string) {
	contentType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || contentType != "application/json" {
		return http.StatusUnsupportedMediaType, "expected application/json"
	}
	r.Body = http.MaxBytesReader(w, r.Body, limitBytes)
	d := json.NewDecoder(r.Body)
	var raw json.RawMessage
	err = d.Decode(&raw)
	if err == nil {
		var extra json.RawMessage
		err = d.Decode(&extra)
		if err == io.EOF {
			raw = bytes.TrimSpace(raw)
			if len(raw) > 0 && raw[0] == '{' {
				typed := json.NewDecoder(bytes.NewReader(raw))
				if strict {
					typed.DisallowUnknownFields()
				}
				if typed.Decode(into) == nil {
					return 0, ""
				}
			}
		}
	}
	var limit *http.MaxBytesError
	if errors.As(err, &limit) {
		return http.StatusRequestEntityTooLarge, "request body too large"
	}
	return http.StatusBadRequest, "invalid request body"
}

func isID(value string) bool {
	// Clients can supply session identifiers containing non-ASCII characters.
	return strings.TrimSpace(value) != "" && utf8.ValidString(value) &&
		utf8.RuneCountInString(value) <= 128 && !strings.ContainsFunc(value, unicode.IsControl)
}

func validID(w http.ResponseWriter, value string) bool {
	if !isID(value) {
		writeError(w, http.StatusBadRequest, "invalid or missing ID")
		return false
	}
	return true
}
