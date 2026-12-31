package contract

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	alarmsdata "github.com/dearsprout/sprout/internal/features/alarms/contract"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	skindata "github.com/dearsprout/sprout/internal/features/skins/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

var (
	ErrInvalidReplyImage     = fmt.Errorf("%w: replyTo requires an artifactId and at most 20 image points or video times within bounds", record.ErrInvalid)
	ErrReplySourceNotFound   = errors.New("reply_source_not_found")
	ErrGoalReferenceNotFound = errors.New("goal_reference_not_found")
)

// ValidMessageID bounds message and attachment references by their UTF-8 byte length.
func ValidMessageID(id string) bool {
	return len(id) <= 1024 && strings.TrimSpace(id) != "" && utf8.ValidString(id) && !strings.ContainsFunc(id, unicode.IsControl)
}

// Connector IDs cannot contain a colon. Model cards share the same durable waits.
const ModelWaitPrefix = "model:"

func WaitCard(id, name string) Card {
	if role, ok := strings.CutPrefix(id, ModelWaitPrefix); ok {
		return Card{Kind: "model_setup", ID: role, Title: name}
	}
	return Card{Kind: "connector_connect", ID: id, Title: "连接" + name}
}

const MaxMessageCards = 4

func (m Message) BrowserCard() bool {
	return m.Role == "assistant" && m.Text == "" && len(m.Cards) == 1 && m.Cards[0].Kind == "browser_run"
}

const MaxReplyAnnotations = 20

type ImagePoint struct {
	X float64 `json:"x"`
	Y float64 `json:"y"`
}

// ReplyImage identifies an image or video on the source message. Points and
// Times are mutually exclusive and follow the user's comment order.
type ReplyImage struct {
	ArtifactID string       `json:"artifactId"`
	Points     []ImagePoint `json:"points,omitempty"`
	Times      []float64    `json:"times,omitempty"`
}

func (i *ReplyImage) Valid() bool {
	if !ValidMessageID(i.ArtifactID) || (i.Points != nil && i.Times != nil) ||
		len(i.Points) > MaxReplyAnnotations || len(i.Times) > MaxReplyAnnotations {
		return false
	}
	for _, p := range i.Points {
		if !(p.X >= 0 && p.X <= 1 && p.Y >= 0 && p.Y <= 1) {
			return false
		}
	}
	for _, seconds := range i.Times {
		if seconds < 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
			return false
		}
	}
	return true
}

// Matches checks the annotations against the verified source, never a
// duration or media type supplied by the caller.
func (i *ReplyImage) Matches(mediaType string, durationMS int64) bool {
	switch mediaType {
	case "image/png", "image/jpeg":
		return i.Times == nil
	case artifactsdata.VideoMediaType:
		for _, seconds := range i.Times {
			if durationMS > 0 && seconds > float64(durationMS)/1000 {
				return false
			}
		}
		return i.Points == nil
	default:
		return false
	}
}

// ReplyCandidate is resolved from a verified image reference for model input only.
type ReplyCandidate struct {
	ID, Title string
	Number    int
}

// ReplyContext adds source metadata for inference without changing the saved snapshot.
type ReplyContext struct {
	ReplyTo
	Widgets  []ReplyWidget
	Stickers []Card
	Alarms   []Card
}

// ReplyWidget is the quoted metadata of a card on the source message, for model input only.
type ReplyWidget struct {
	ID      string `json:"widget_id"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

// AlarmReference records the schedule confirmed when the reply was published.
type AlarmReference struct {
	Schedule       alarmsdata.Schedule `json:"schedule"`
	ExpectedFireAt time.Time           `json:"expectedFireAt,omitzero"`
}

// ReplyInput identifies a visible source and at most one selected object.
type ReplyInput struct {
	MessageID string `json:"messageId"`
	*ReplyImage
	WidgetID  string `json:"widgetId,omitempty"`
	StickerID string `json:"stickerId,omitempty"`
}

func (r *ReplyInput) Image() *ReplyImage {
	if r == nil {
		return nil
	}
	return r.ReplyImage
}

// ReplyTo is the display snapshot captured when the reply was accepted.
type ReplyTo struct {
	ReplyInput
	Title     string          `json:"title"`
	Summary   string          `json:"summary,omitempty"`
	Candidate *ReplyCandidate `json:"-"`
}

// IdeaReference is set when the message started the idea, not only quoted it.
type IdeaReference struct {
	SelectedItemIDs []string `json:"selectedItemIds,omitempty"`
}

// Card carries one display object. Icons are resolved at read time.
type Card struct {
	Kind       string   `json:"kind"`
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Icon       *AppIcon `json:"icon,omitempty"`
	IconName   string   `json:"iconName,omitempty"`
	SessionID  string   `json:"sessionId,omitempty"`
	Summary    string   `json:"summary,omitempty"`
	MediaType  string   `json:"mediaType,omitempty"`
	Width      int      `json:"width,omitempty"`
	Height     int      `json:"height,omitempty"`
	URL        string   `json:"url,omitempty"`
	ArtifactID string   `json:"artifactId,omitempty"`
	*skindata.Card
	*IdeaReference
	*AlarmReference
}

// Keep fields from unrelated card kinds out of both storage and responses.
func (r Card) MarshalJSON() ([]byte, error) {
	type plain Card
	out := plain{Kind: r.Kind, ID: r.ID, Title: r.Title}
	switch r.Kind {
	case "app":
		out.Icon = r.Icon
	case "idea":
		out.Summary, out.IconName, out.IdeaReference = r.Summary, r.IconName, r.IdeaReference
	case "feed_post":
		out.Summary, out.IconName = r.Summary, r.IconName
	case "goal", "widget":
		out.SessionID, out.Summary = r.SessionID, r.Summary
	case "task", "mail_thread", "model_setup", "connector_connect":
	case "sticker":
		return json.Marshal(struct {
			Kind      string `json:"kind"`
			ID        string `json:"id"`
			Title     string `json:"title"`
			Summary   string `json:"summary"`
			MediaType string `json:"mediaType"`
			Width     int    `json:"width"`
			Height    int    `json:"height"`
		}{r.Kind, r.ID, r.Title, r.Summary, r.MediaType, r.Width, r.Height})
	case "link":
		out.URL = r.URL
	case "browser_run":
		out.URL, out.Summary = r.URL, r.Summary
	case "avatar_share":
		out.SessionID, out.ArtifactID, out.Summary = r.SessionID, r.ArtifactID, r.Summary
	case "alarm":
		out.AlarmReference = r.AlarmReference
	case "skin":
		out.Card = r.Card
	default:
		return nil, fmt.Errorf("unknown card kind %q", r.Kind)
	}
	return json.Marshal(out)
}
