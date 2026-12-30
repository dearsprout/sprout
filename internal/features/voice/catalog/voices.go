package catalog

import recorderr "github.com/dearsprout/sprout/internal/shared/record"

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
)

var ErrVoiceCatalogUnknown = errors.New("voice catalog is unavailable")

const (
	voiceAvailable   = "available"
	voiceEmpty       = "empty"
	voiceUnknown     = "unknown"
	voiceUnavailable = "unavailable"
	maxVoiceOptions  = 256
)

var voiceIDPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`)

type Voice struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	Description string        `json:"description,omitempty"`
	Language    string        `json:"language,omitempty"`
	Preview     *VoicePreview `json:"preview,omitempty"`
}

type VoiceSelection struct {
	VoiceID  string `json:"voiceId,omitempty"`
	Source   string `json:"source"`
	Status   string `json:"status"`
	Revision int64  `json:"revision"`
}

type VoiceCatalog struct {
	Status  string         `json:"status"`
	Reason  string         `json:"reason,omitempty"`
	Voices  []Voice        `json:"voices"`
	Current VoiceSelection `json:"current"`
}

type catalogVoice struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Description     string `json:"description,omitempty"`
	Language        string `json:"language,omitempty"`
	ProviderVoiceID string `json:"providerVoiceId,omitempty"`
	PreviewFile     string `json:"previewFile,omitempty"`
}

type catalogDocument struct {
	Provider string         `json:"provider,omitempty"`
	Default  string         `json:"defaultVoiceId,omitempty"`
	Voices   []catalogVoice `json:"voices"`
}

type voicePreference struct {
	VoiceID  string `json:"voiceId,omitempty"`
	Revision int64  `json:"revision"`
}

type Voices struct {
	home           string
	catalogPath    string
	preferencePath string
	providerVoices func(string, string) bool
	mu             sync.Mutex
}

func NewVoices(home string) *Voices {
	return &Voices{home: home, catalogPath: filepath.Join(home, "voices", "catalog.json"), preferencePath: filepath.Join(home, "user", "voice.json")}
}

// SetProviderVoices binds the catalog to the provider capabilities before serving requests.
func (s *Voices) SetProviderVoices(voices func(string, string) bool) {
	s.providerVoices = voices
}

func (s *Voices) Catalog(provider ...string) VoiceCatalog {
	catalog, status, reason := s.readCatalog(provider...)
	pref, err := s.readPreference()
	result := VoiceCatalog{Status: status, Reason: reason, Voices: make([]Voice, 0, len(catalog.Voices)),
		Current: resolveVoice(catalog, status, pref, err)}
	if len(catalog.Voices) == 0 {
		return result
	}
	previews, _ := s.openPreviews()
	if previews != nil {
		defer previews.Close()
	}
	checked := make(map[string]bool)
	var scratch []byte
	for _, option := range catalog.Voices {
		voice := Voice{ID: option.ID, Name: option.Name, Description: option.Description, Language: option.Language}
		if previews != nil && validPreviewFilename(option.PreviewFile) {
			playable, ok := checked[option.PreviewFile]
			if !ok {
				_, err := readVoicePreview(previews, option.PreviewFile, &scratch)
				playable = err == nil
				checked[option.PreviewFile] = playable
			}
			if playable {
				voice.Preview = &VoicePreview{URL: "/api/v1/voice/catalog/" + voice.ID + "/preview", MediaType: voicePreviewMediaType}
			}
		}
		result.Voices = append(result.Voices, voice)
	}
	return result
}

func (s *Voices) Current(provider ...string) VoiceSelection {
	catalog, status, _ := s.readCatalog(provider...)
	pref, err := s.readPreference()
	return resolveVoice(catalog, status, pref, err)
}

func (s *Voices) Select(id *string, provider ...string) (VoiceSelection, error) {
	if id != nil && !voiceIDPattern.MatchString(*id) {
		return VoiceSelection{}, fmt.Errorf("%w: invalid voice ID", recorderr.ErrInvalid)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	catalog, status, _ := s.readCatalog(provider...)
	var choice string
	if id != nil {
		if status == voiceUnknown {
			return VoiceSelection{}, ErrVoiceCatalogUnknown
		}
		choice = *id
		if _, ok := catalog.find(choice); !ok {
			return VoiceSelection{}, recorderr.ErrNotFound
		}
	}
	pref, err := s.readPreference()
	if err != nil {
		return VoiceSelection{}, err
	}
	if choice != pref.VoiceID {
		pref.VoiceID = choice
		pref.Revision++
		if err := writeDocument(s.preferencePath, pref); err != nil {
			return VoiceSelection{}, err
		}
	}
	return resolveVoice(catalog, status, pref, nil), nil
}

// ActiveVoiceID resolves an explicit OpenAI Realtime mapping at call admission.
// The caller checks that its configured provider accepts the resulting ID.
func (s *Voices) ActiveVoiceID(provider ...string) string {
	catalog, status, _ := s.readCatalog(provider...)
	if status != voiceAvailable || catalog.Provider == "" {
		return ""
	}
	pref, err := s.readPreference()
	current := resolveVoice(catalog, status, pref, err)
	voice, _ := catalog.find(current.VoiceID)
	return voice.ProviderVoiceID
}

func (s *Voices) readCatalog(provider ...string) (catalogDocument, string, string) {
	var catalog catalogDocument
	path, id := s.catalogPath, ""
	if len(provider) > 0 && provider[0] != "" && provider[0] != "openai-realtime" {
		id = provider[0]
		if !voiceIDPattern.MatchString(id) {
			return catalog, voiceUnknown, "not_configured"
		}
		path = filepath.Join(s.home, "voices", "providers", id+".json")
	}
	err := readDocument(path, 256<<10, &catalog)
	if id != "" && catalog.Provider == "" {
		catalog.Provider = id
	}
	if errors.Is(err, os.ErrNotExist) {
		return catalogDocument{}, voiceUnknown, "not_configured"
	}
	if err != nil || !catalog.valid() || (id == "" && catalog.Provider != "" && catalog.Provider != "openai-realtime") || (id != "" && catalog.Provider != id) {
		return catalogDocument{}, voiceUnknown, "catalog_unreadable"
	}
	if len(provider) > 0 && provider[0] != "" && catalog.Provider != "" {
		if accepts := s.providerVoices; accepts != nil {
			catalog.Voices = slices.DeleteFunc(catalog.Voices, func(voice catalogVoice) bool {
				return !accepts(provider[0], voice.ProviderVoiceID)
			})
			if _, found := catalog.find(catalog.Default); !found {
				catalog.Default = ""
			}
		}
	}
	if len(catalog.Voices) == 0 {
		return catalog, voiceEmpty, ""
	}
	return catalog, voiceAvailable, ""
}

func (s *Voices) readPreference() (voicePreference, error) {
	var preference voicePreference
	err := readDocument(s.preferencePath, 16<<10, &preference)
	if errors.Is(err, os.ErrNotExist) {
		return voicePreference{}, nil
	}
	if err == nil && (preference.Revision < 0 || preference.VoiceID != "" && !voiceIDPattern.MatchString(preference.VoiceID)) {
		err = errors.New("invalid voice preference")
	}
	return preference, err
}

func (d catalogDocument) valid() bool {
	if d.Voices == nil || len(d.Voices) > maxVoiceOptions || d.Provider != "" && !voiceIDPattern.MatchString(d.Provider) {
		return false
	}
	ids := make(map[string]struct{}, len(d.Voices))
	for _, voice := range d.Voices {
		if _, exists := ids[voice.ID]; exists || !voiceIDPattern.MatchString(voice.ID) ||
			strings.TrimSpace(voice.Name) == "" || !validText(voice.Name, 120) ||
			!validText(voice.Description, 600) || !validText(voice.Language, 40) ||
			voice.ProviderVoiceID != "" && (d.Provider == "" || !voiceIDPattern.MatchString(voice.ProviderVoiceID)) {
			return false
		}
		ids[voice.ID] = struct{}{}
	}
	_, present := ids[d.Default]
	return d.Default == "" || present
}

func (d catalogDocument) find(id string) (catalogVoice, bool) {
	for _, voice := range d.Voices {
		if voice.ID == id {
			return voice, true
		}
	}
	return catalogVoice{}, false
}

func resolveVoice(catalog catalogDocument, catalogStatus string, pref voicePreference, prefErr error) VoiceSelection {
	if prefErr != nil {
		return VoiceSelection{Status: voiceUnknown, Source: "none"}
	}
	result := VoiceSelection{VoiceID: pref.VoiceID, Status: voiceEmpty, Source: "none", Revision: pref.Revision}
	switch {
	case result.VoiceID != "":
		result.Source = "stored"
	case catalog.Default != "":
		result.VoiceID, result.Source = catalog.Default, "default"
	}
	if catalogStatus == voiceUnknown {
		result.Status = voiceUnknown
	} else if result.VoiceID != "" {
		_, exists := catalog.find(result.VoiceID)
		result.Status = voiceUnavailable
		if exists {
			result.Status = voiceAvailable
		}
	}
	return result
}
