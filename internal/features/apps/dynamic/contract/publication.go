package contract

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	Kind        = "dynamic_page"
	Entry       = "index.html"
	MediaType   = "text/html; charset=utf-8"
	MaxPage     = 256 << 10
	MaxProgram  = 64 << 10
	MaxState    = 128 << 10
	MaxArgs     = 32 << 10
	MaxResult   = 128 << 10
	MaxCommands = 32
)

var (
	NamePattern    = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
	idPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	versionPattern = regexp.MustCompile(`^[a-f0-9]{64}$`)
	pagePrefix     = regexp.MustCompile(`^<!doctype html>[ \t\r\n]*(?:<html(?: lang="[A-Za-z0-9-]{1,35}")?>[ \t\r\n]*)?<head>`)
)

var ErrPublicationChanged = errors.New("publication_changed")

var ErrOperationMissing = errors.New("app_operation_not_found")

var ErrOperationFailed = errors.New("app_operation_failed")

var ErrRuntimeBusy = errors.New("app_runtime_busy")

var ErrStateChanged = errors.New("app_state_changed")

var ErrActionIDConflict = errors.New("action_call_id_conflict")

type Source struct {
	Title        string          `json:"title"`
	HTML         string          `json:"html"`
	Program      string          `json:"program"`
	InitialState json.RawMessage `json:"initialState,omitempty"`
	Capabilities []Capability    `json:"capabilities,omitempty"`
}

type Resource struct {
	Name      string `json:"name"`
	MediaType string `json:"mediaType"`
	Size      int    `json:"size"`
	SHA256    string `json:"sha256"`
}

type Publication struct {
	AppID        string       `json:"appId"`
	Kind         string       `json:"kind"`
	Version      string       `json:"version"`
	Title        string       `json:"title"`
	Entry        string       `json:"entry"`
	Resources    []Resource   `json:"resources"`
	PublishedAt  time.Time    `json:"publishedAt"`
	Revision     int64        `json:"revision"`
	Capabilities []Capability `json:"capabilities,omitempty"`
}

type Definition struct {
	Queries      []string     `json:"queries"`
	Actions      []string     `json:"actions"`
	Capabilities []Capability `json:"capabilities,omitempty"`
}

type Update struct {
	AppID              string   `json:"appId"`
	Version            string   `json:"version"`
	Revision           int64    `json:"revision"`
	InvalidatedQueries []string `json:"invalidatedQueries"`
}

type Call struct {
	Name string
	Args json.RawMessage
	ID   string
}

type Reply struct {
	Data               json.RawMessage `json:"data"`
	Revision           int64           `json:"revision"`
	InvalidatedQueries []string        `json:"invalidatedQueries,omitempty"`
	Task               *TaskHandle     `json:"task,omitempty"`
}

func (s Source) Normalize() (Source, error) {
	s.Title = strings.TrimSpace(s.Title)
	titleOK := s.Title != "" && utf8.ValidString(s.Title) &&
		utf8.RuneCountInString(s.Title) <= 100 && !strings.ContainsFunc(s.Title, unicode.IsControl)
	page := []byte(s.HTML)
	if !titleOK || !utf8.Valid(page) || len(page) > MaxPage ||
		!pagePrefix.Match(page) ||
		strings.ContainsRune(s.HTML, 0) || strings.TrimSpace(s.Program) == "" ||
		len(s.Program) > MaxProgram || !utf8.ValidString(s.Program) || strings.ContainsRune(s.Program, 0) {
		return Source{}, recorderr.ErrInvalid
	}
	if len(s.InitialState) == 0 {
		s.InitialState = json.RawMessage("{}")
	}
	if !ValidObject(s.InitialState, MaxState) {
		return Source{}, recorderr.ErrInvalid
	}
	rules, err := NormalizeCapabilities(s.Capabilities)
	if err != nil {
		return Source{}, err
	}
	s.Capabilities = rules
	return s, nil
}

func ValidVersion(version string) bool { return versionPattern.MatchString(version) }

func (s Source) Describe(id string) Publication {
	hash := sha256.Sum256([]byte(s.HTML))
	return Publication{
		AppID: id, Kind: Kind, Title: s.Title, Entry: Entry, Capabilities: s.Capabilities,
		Version: s.Version(),
		Resources: []Resource{{
			Name: Entry, MediaType: MediaType, Size: len(s.HTML), SHA256: hex.EncodeToString(hash[:]),
		}},
	}
}

func (s Source) Version() string {
	body, _ := json.Marshal(struct {
		Title, HTML, Program string
		Capabilities         []Capability `json:"capabilities,omitempty"`
	}{s.Title, s.HTML, s.Program, s.Capabilities})
	sum := sha256.Sum256(body)
	return hex.EncodeToString(sum[:])
}

func (c *Call) Normalize(action bool) error {
	if len(c.Args) == 0 {
		c.Args = json.RawMessage("{}")
	}
	if !NamePattern.MatchString(c.Name) || !ValidObject(c.Args, MaxArgs) ||
		(action && !idPattern.MatchString(c.ID)) {
		return recorderr.ErrInvalid
	}
	return nil
}

func (c Call) Fingerprint(version string) ([sha256.Size]byte, error) {
	decoder := json.NewDecoder(bytes.NewReader(c.Args))
	decoder.UseNumber()
	var args any
	if err := decoder.Decode(&args); err != nil {
		return [sha256.Size]byte{}, recorderr.ErrInvalid
	}
	body, err := json.Marshal(struct {
		Version, Name string
		Args          any
	}{version, c.Name, args})
	if err != nil {
		return [sha256.Size]byte{}, recorderr.ErrInvalid
	}
	return sha256.Sum256(body), nil
}

func ValidObject(data json.RawMessage, limit int) bool {
	data = bytes.TrimSpace(data)
	return len(data) != 0 && len(data) <= limit && data[0] == '{' && json.Valid(data)
}
