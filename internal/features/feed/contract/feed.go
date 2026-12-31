package contract

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	icons "github.com/dearsprout/sprout/internal/features/icons/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"net/url"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

const (
	WorkKind          = workdata.KindFeed
	OriginIntro       = "intro"
	OriginGenerated   = "generated"
	MaxBrief          = 4000
	MaxPrompt         = 4000
	MaxPage           = 50
	MaxDrafts         = 7
	TriggerRegenerate = "regenerate"
)

type Post struct {
	ImageURLs []string `json:"imageUrls,omitempty"`
	Editorial
	Icon         string     `json:"icon"`
	EditionID    string     `json:"editionId,omitempty"`
	Position     int        `json:"position,omitempty"`
	ID           string     `json:"id"`
	Origin       string     `json:"origin"`
	Category     string     `json:"category,omitempty"`
	Title        string     `json:"title"`
	Body         string     `json:"body"`
	Why          string     `json:"why,omitempty"`
	SourceURL    string     `json:"sourceUrl,omitempty"`
	ImageURL     string     `json:"imageUrl,omitempty"`
	PublishedAt  time.Time  `json:"publishedAt"`
	Reaction     *Reaction  `json:"reaction"`
	Discussions  int        `json:"discussions"`
	Temporary    bool       `json:"temporary,omitempty"`
	SeenAt       *time.Time `json:"seenAt,omitempty"`
	PostRevision int64      `json:"postRevision"`
}

type Reaction string

func (r Reaction) Valid() bool {
	return r == "like" || r == "love" || r == "dislike"
}

type Preferences struct {
	Prompt    string    `json:"prompt"`
	UpdatedAt time.Time `json:"updatedAt"`
	Revision  int64     `json:"revision"`
}

type Snapshot struct {
	TimeZone      string `json:"-"` // Schedule zone captured with this page for local-day projections.
	Posts         []Post `json:"posts"`
	Revision      int64  `json:"revision"`
	OrderRevision int64  `json:"orderRevision"`
	NextCursor    string `json:"nextCursor,omitempty"`
}

type Cursor struct {
	PublishedAt   time.Time `json:"publishedAt"`
	ID            string    `json:"id"`
	OrderRevision *int64    `json:"orderRevision,omitempty"`
}

func (c Cursor) Encode() string {
	data, _ := json.Marshal(c)
	return base64.RawURLEncoding.EncodeToString(data)
}

type RunRequest struct {
	ID              string                 `json:"id,omitempty"`
	SessionID       string                 `json:"sessionId"`
	Instruction     string                 `json:"instruction"`
	Model           string                 `json:"model,omitempty"`
	SourceURL       string                 `json:"sourceUrl,omitempty"`
	ImageArtifactID string                 `json:"imageArtifactId,omitempty"`
	ParentWorkID    string                 `json:"-"`
	ModelRequest    *workdata.ModelRequest `json:"-"`
}

type Run struct {
	Warnings       []string        `json:"warnings,omitempty"`
	TerminalReason string          `json:"terminalReason,omitempty"`
	StageMetrics   json.RawMessage `json:"stageMetrics,omitempty"`
	Stage          string          `json:"stage,omitempty"`
	ID             string          `json:"id"`
	SessionID      string          `json:"sessionId"`
	Trigger        string          `json:"trigger"`
	State          string          `json:"state"`
	PostID         string          `json:"postId,omitempty"`
	Error          string          `json:"error,omitempty"`
	CreatedAt      time.Time       `json:"createdAt"`
	UpdatedAt      time.Time       `json:"updatedAt"`
	PromptRevision *int64          `json:"promptRevision,omitempty"`
	PostIDs        []string        `json:"postIds,omitempty"`
}

type Plan struct {
	*PulseFacts
	Edition          *Edition       `json:"edition,omitempty"`
	Instruction      string         `json:"instruction"`
	SourceURL        string         `json:"sourceUrl,omitempty"`
	AllowColdTopics  bool           `json:"-"`
	Prompt           string         `json:"prompt"`
	PromptRevision   int64          `json:"promptRevision,omitempty"`
	Trigger          string         `json:"trigger,omitempty"`
	ScheduledLane    string         `json:"scheduledLane,omitempty"`
	SystemSchedule   bool           `json:"systemSchedule,omitempty"`
	Locale           string         `json:"locale,omitempty"`
	Coverage         []Coverage     `json:"coverage,omitempty"`
	Feedback         []Feedback     `json:"feedback,omitempty"`
	FeedbackRevision int64          `json:"feedbackRevision,omitempty"`
	TasteNotes       []TasteNote    `json:"tasteNotes,omitempty"`
	ReaderContext    *ReaderContext `json:"readerContext,omitempty"`
}

const PulseHistoryWindow = 24 * time.Hour

// PulseFacts is frozen with the edition before either Pulse seat starts.
type PulseFacts struct {
	Published24h int         `json:"published24h"`
	RecentMisses []PulseMiss `json:"recentMisses,omitempty"`
}

type PulseMiss struct {
	Topic  string    `json:"topic"`
	Reason string    `json:"reason"`
	At     time.Time `json:"at"`
}

// ReaderContext is scoped private evidence for local editorial decisions. It is
// not a public research plan and must never be used to construct search queries.
type ReaderContext struct {
	ObservedAt    time.Time           `json:"observedAt"`
	Items         []ReaderContextItem `json:"items"`
	MemoryVersion string              `json:"memoryVersion,omitempty"`
}

type ReaderContextItem struct {
	ID     string    `json:"id"`
	Kind   string    `json:"kind"`
	Text   string    `json:"text"`
	At     time.Time `json:"at,omitempty"`
	Role   string    `json:"role,omitempty"`
	Status string    `json:"status,omitempty"`
	Source string    `json:"source,omitempty"`
}

type Coverage struct {
	Seen     bool   `json:"seen"`
	Title    string `json:"title"`
	Category string `json:"category,omitempty"`
	Topic    string `json:"topic,omitempty"`
	// Pulse attaches the rolling totals once, on the newest post for this topic.
	TopicCount24h       int       `json:"topicCount24h,omitempty"`
	TopicPrimaryURLs24h []string  `json:"topicPrimaryUrls24h,omitempty"`
	SourceURL           string    `json:"sourceUrl,omitempty"`
	Summary             string    `json:"summary,omitempty"`
	Body                string    `json:"body,omitempty"`
	Sources             []Source  `json:"sources,omitempty"`
	PublishedAt         time.Time `json:"publishedAt"`
}

type Feedback struct {
	Title      string     `json:"title"`
	Category   string     `json:"category,omitempty"`
	Reaction   *Reaction  `json:"reaction,omitempty"`
	Discussion bool       `json:"discussion,omitempty"`
	Shared     bool       `json:"shared,omitempty"`
	Taste      Taste      `json:"taste,omitempty"`
	ObservedAt *time.Time `json:"observedAt,omitempty"`
}

// Taste describes a direct signal on the specific post. It does not rank a
// category or infer the reader's opinion from a visit, a read, or conversation.
type Taste string

func (f Feedback) ObservedTaste() Taste {
	if f.Reaction != nil {
		switch *f.Reaction {
		case "love":
			return "strong_positive"
		case "like":
			return "positive"
		case "dislike":
			return "negative"
		}
	}
	if f.Discussion || f.Shared {
		return "neutral"
	}
	return ""
}

// IconHint ignores invalid optional choices without relaxing the decoder for
// any other field of a writer unit or publication.
type IconHint string

func (h *IconHint) UnmarshalJSON(raw []byte) error {
	var name string
	*h = ""
	if json.Unmarshal(raw, &name) == nil && icons.Valid(name) {
		*h = IconHint(name)
	}
	return nil
}

type Draft struct {
	Editorial
	Icon      IconHint `json:"icon,omitempty"`
	Title     string   `json:"title"`
	Body      string   `json:"body"`
	Why       string   `json:"why"`
	Category  string   `json:"category,omitempty"`
	SourceURL string   `json:"sourceUrl,omitempty"`
}

type Publication struct {
	Drafts []Draft `json:"drafts"`
}

type Event struct {
	Post             *Post     `json:"post,omitempty"`
	Lane             string    `json:"lane,omitempty"`
	NewCount         int       `json:"newCount,omitempty"`
	Revision         int64     `json:"revision"`
	Kind             string    `json:"kind"`
	PostID           string    `json:"postId,omitempty"`
	RunID            string    `json:"runId,omitempty"`
	At               time.Time `json:"createdAt"`
	PreviousReaction *Reaction `json:"previousReaction,omitempty"`
	Reaction         *Reaction `json:"reaction,omitempty"`
}

func ValidID(value string) bool {
	return value != "" && len(value) <= 128 && strings.IndexFunc(value, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) < 0
}

func NormalizeRequest(request RunRequest) (RunRequest, error) {
	request.Instruction = strings.TrimSpace(request.Instruction)
	request.SourceURL = strings.TrimSpace(request.SourceURL)
	if !ValidID(request.ID) || !ValidText(request.Instruction, MaxBrief) ||
		!validReferenceID(request.SessionID) || (request.ImageArtifactID != "" && !validReferenceID(request.ImageArtifactID)) {
		return RunRequest{}, fmt.Errorf("%w: invalid feed run ID or instruction", recorderr.ErrInvalid)
	}
	if request.SourceURL != "" && !ValidSourceURL(request.SourceURL) {
		return RunRequest{}, fmt.Errorf("%w: invalid source URL", recorderr.ErrInvalid)
	}
	return request, nil
}

func ValidSourceURL(value string) bool {
	u, err := url.Parse(value)
	return err == nil && len(value) <= 2048 && (u.Scheme == "https" || u.Scheme == "http") &&
		u.Hostname() != "" && u.User == nil && !strings.ContainsAny(value, "\r\n\t\\")
}

func validReferenceID(value string) bool {
	return strings.TrimSpace(value) != "" && utf8.ValidString(value) &&
		utf8.RuneCountInString(value) <= 128 && !strings.ContainsFunc(value, unicode.IsControl)
}

func NormalizePrompt(value string) (string, error) {
	value = strings.TrimSpace(value)
	if !ValidText(value, MaxPrompt) {
		return "", fmt.Errorf("%w: feed prompt must contain between 1 and %d characters", recorderr.ErrInvalid, MaxPrompt)
	}
	return value, nil
}

func ValidText(value string, maxRunes int) bool {
	return value != "" && utf8.ValidString(value) && utf8.RuneCountInString(value) <= maxRunes &&
		!strings.ContainsFunc(value, func(r rune) bool { return unicode.IsControl(r) && r != '\n' && r != '\r' && r != '\t' })
}

func (p Post) Summary(limit int) string {
	if limit < 1 {
		return ""
	}
	summary := []rune(strings.Join(strings.Fields(p.Body), " "))
	if len(summary) > limit {
		summary = append(summary[:limit-1], '…')
	}
	return string(summary)
}

func Reference(post Post) chatdata.Card {
	return chatdata.Card{Kind: "feed_post", ID: post.ID, Title: post.Title, Summary: post.Summary(360)}
}

// SetImages keeps the cover URL stable for single-image cards and chat citations.
func (p *Post) SetImages() {
	if p.CoverID != "" && p.ImageURL == "" {
		p.ImageURL = "/api/v1/feed/posts/" + url.PathEscape(p.ID) + "/image"
	}
	if p.ImageURL == "" {
		return
	}
	p.ImageURLs = []string{p.ImageURL}
	for i := range p.ExtraImageIDs {
		p.ImageURLs = append(p.ImageURLs, fmt.Sprintf("%s?index=%d", p.ImageURL, i+1))
	}
}
