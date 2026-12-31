package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"
	"time"
	"unicode/utf8"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	goalsdata "github.com/dearsprout/sprout/internal/features/goals/contract"
	ideasdata "github.com/dearsprout/sprout/internal/features/ideas/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

const (
	WorkKind             = workdata.KindProactivity
	PreparationExhausted = "background preparation unavailable after retries"
	EvidenceChanged      = "background evidence changed"
	ContextChanged       = "background context changed before source resolution"
	ModelBackoffLimit    = 5
)

type Message struct {
	ID   string    `json:"id"`
	Role string    `json:"role"`
	Text string    `json:"text"`
	At   time.Time `json:"at"`
}

type Prior struct {
	ReviewReason   string     `json:"reviewReason,omitempty"`
	DeliveryReason string     `json:"deliveryReason,omitempty"`
	DeliveredAt    *time.Time `json:"deliveredAt,omitempty"`
	UserSpokeAfter *bool      `json:"userSpokeAfter,omitempty"`
	Key            string     `json:"key"`
	State          string     `json:"state"`
	Text           string     `json:"text"`
	Reason         string     `json:"reason,omitempty"`
	At             time.Time  `json:"at"`
}

// Trigger contains only user-originated changes. It is never an evidence
// signature, an execution grant or model input.
type Trigger struct {
	Apps     string `json:"apps,omitempty"`
	UserSeq  int64  `json:"userSeq"`
	Goals    string `json:"goals"`
	Memory   string `json:"memory"`
	Feedback string `json:"feedback"`
}

type Packet struct {
	FollowupGuidance string     `json:"followupGuidance,omitempty"`
	QuietFrom        string     `json:"quietFrom,omitempty"`
	QuietTo          string     `json:"quietTo,omitempty"`
	QuietTimeZone    string     `json:"quietTimeZone,omitempty"`
	LocalTime        string     `json:"localTime,omitempty"`
	TimeZone         string     `json:"timeZone,omitempty"`
	LastDeliveredAt  *time.Time `json:"lastDeliveredAt,omitempty"`
	Apps             []App      `json:"apps,omitempty"`
	// Only the scheduler consumes these flags. A calendar opportunity is not a new user fact.
	CheckDue             bool                                   `json:"checkDue,omitempty"`
	NewFacts             bool                                   `json:"newFacts,omitempty"`
	MessageThrough       int64                                  `json:"messageThrough,omitempty"`
	Trigger              *Trigger                               `json:"trigger,omitempty"`
	IdeaMaintenance      *IdeaMaintenanceBatch                  `json:"ideaMaintenance,omitempty"`
	LocalResearch        *LocalResearch                         `json:"localResearch,omitempty"`
	SessionID            string                                 `json:"sessionId"`
	Signature            string                                 `json:"signature"`
	ObservedAt           time.Time                              `json:"observedAt"`
	Messages             []Message                              `json:"messages"`
	Goals                []goalsdata.Goal                       `json:"goals"`
	History              []Prior                                `json:"history"`
	Ideas                []ideasdata.Summary                    `json:"ideas"`
	IdeaHistory          []IdeaHistory                          `json:"ideaHistory"`
	IdeaFeedback         map[string]string                      `json:"ideaFeedback,omitempty"`
	Progress             []GoalProgress                         `json:"progress"`
	UserContext          *UserContext                           `json:"userContext,omitempty"`
	Capabilities         []ideasdata.Capability                 `json:"capabilities,omitempty"`
	Research             *Research                              `json:"publicResearch,omitempty"`
	ConnectorDefinitions []connectorcontract.ResearchDefinition `json:"connectorDefinitions,omitempty"`
	ConnectorSources     []ConnectorSource                      `json:"connectorSources,omitempty"`
	ConnectorResolution  *ConnectorResolution                   `json:"connectorResolution,omitempty"`
	ResearchEpoch        int64                                  `json:"researchEpoch,omitempty"`
	Evaluation           *Evaluation                            `json:"evaluation,omitempty"`
	CapabilityResearch   *CapabilityResearch                    `json:"capabilityResearch,omitempty"`
}

// Evaluation is the last actually evaluated fact set, not the last attempted
// source inventory. It survives a denied-only observation without replaying
// yesterday's local evidence. Internal metadata is omitted by ModelPacket.
type Evaluation struct {
	Core    string   `json:"core"`
	Sources []string `json:"sources,omitempty"`
}

// Resolution is a durable pre-model decision, never permission to restore an
// omitted source later. It deliberately contains no account or content fields.
type ConnectorResolution struct {
	Version     int `json:"version"`
	Unavailable int `json:"unavailable"`
	Denied      int `json:"denied"`
	// Opaque observation IDs retain admission history without restoring any
	// excluded source content, account metadata, or authorization.
	ObservedSourceIDs []string `json:"observedSourceIds,omitempty"`
	NoNewFacts        bool     `json:"noNewFacts,omitempty"`
	// A later successful sync is an observable recovery event. Neither the
	// clock nor a provider configuration/stub change advances this watermark.
	UnavailableVerifiedAt map[string]time.Time `json:"unavailableVerifiedAt,omitempty"`
}

// A private observation, never authority to mutate a goal or act externally.
type UserContext struct {
	Version     string `json:"version"`
	Identity    string `json:"identity,omitempty"`
	Soul        string `json:"soul,omitempty"`
	Memory      string `json:"memory,omitempty"`
	Unavailable bool   `json:"unavailable,omitempty"`
}

type IdeaHistory struct {
	Key               string            `json:"key"`
	Summary           ideasdata.Summary `json:"summary"`
	Active            bool              `json:"active"`
	Activated         bool              `json:"activated"`
	CreatedAt         time.Time         `json:"createdAt"`
	Available         bool              `json:"available"`
	UnavailableReason string            `json:"unavailableReason,omitempty"`
}

type GoalProgress struct {
	GoalID string    `json:"goalId"`
	ID     string    `json:"id"`
	Body   string    `json:"body"`
	At     time.Time `json:"at"`
}

type Citation struct {
	MessageID string `json:"messageId"`
	Quote     string `json:"quote"`
}

type Opportunity struct {
	EvidenceApps         []AppCitation `json:"evidenceApps,omitempty"`
	Key                  string        `json:"key"`
	Kind                 string        `json:"kind"`
	Text                 string        `json:"text"`
	Reason               string        `json:"reason"`
	Evidence             []Citation    `json:"evidence"`
	ExpiresAt            time.Time     `json:"expiresAt"`
	NotBefore            *time.Time    `json:"notBefore,omitempty"`
	EvidenceSourceIDs    []string      `json:"evidenceSourceIds,omitempty"`
	EvidenceConnectorIDs []string      `json:"evidenceConnectorIds,omitempty"`
}

type Proposal struct {
	Opportunities []Opportunity `json:"opportunities"`

	Ideas       []ideasdata.Proposal `json:"ideas"`
	RetireIdeas []IdeaRetirement     `json:"retireIdeas"`
}

type IdeaRetirement struct {
	Key      string     `json:"key"`
	Evidence []Citation `json:"evidence"`
}

type Rejection struct {
	Key    string `json:"key"`
	Reason string `json:"reason"`
}

type Selection struct {
	NextCheckAt string      `json:"nextCheckAt,omitempty"`
	Rejections  []Rejection `json:"rejections,omitempty"`
	Keys        []string    `json:"keys"`

	IdeaKeys       []string `json:"ideaKeys"`
	RetireIdeaKeys []string `json:"retireIdeaKeys,omitempty"`
	Reason         string   `json:"reason"`
}

func Key(value string) bool {
	if len(value) < 1 || len(value) > 160 || strings.HasPrefix(value, "withheld:") || strings.HasPrefix(value, "proactive:") {
		return false
	}
	for _, c := range value {
		if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-' || c == '_' || c == ':' || c == '.') {
			return false
		}
	}
	return true
}

func Text(value string, max int) bool {
	return strings.TrimSpace(value) != "" && len(value) <= max && utf8.ValidString(value) && !strings.ContainsRune(value, 0)
}

func Digest(value any) string {
	raw, _ := json.Marshal(value)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}
