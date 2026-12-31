package contract

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	dynamicdata "github.com/dearsprout/sprout/internal/features/apps/dynamic/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
)

type Brief struct {
	UpgradeToDynamic bool   `json:"upgrade_to_dynamic,omitempty"`
	ForceNew         bool   `json:"-"`
	Title            string `json:"title"`
	Request          string `json:"request"`
	Kind             string `json:"kind"`
	AppID            string `json:"app_id,omitempty"`
	Materials        string `json:"materials,omitempty"`
	Refresh          string `json:"refresh,omitempty"`
}

// An upgrade starts a new state, unlike an edit of a live dynamic app.
func (b Brief) HasLiveState() bool {
	return b.AppID != "" && b.Kind == "dynamic" && !b.UpgradeToDynamic
}

// PublishedPage is input to local style extraction only.
type PublishedPage struct {
	Title string
	HTML  string
}

type Plan struct {
	Icon         string                   `json:"icon,omitempty"`
	Data         map[string]string        `json:"data_plan"`
	Design       map[string]string        `json:"design_brief"`
	Capabilities []dynamicdata.Capability `json:"capabilities,omitempty"`
}

const (
	RepeatedAuditReason    = "app_audit_repeated_errors"
	ReviewIncompleteReason = "app_review_incomplete"
	ReviewRejectedReason   = "app_review_rejected"

	ReviewAdvisory    = "advisory"
	ReviewUnavailable = "unavailable"
	ReviewWaived      = "waived"
	ReviewImprove     = "improve"
	ReviewPassed      = "passed"
	ReviewRejected    = "rejected"
	ReviewIncomplete  = "incomplete"
)

type ReviewResult struct {
	Status string   `json:"status"`
	Issues []string `json:"issues"`
}

// A failed request never overwrites the last completed review. Only the
// result is exposed to the builder, never the private comparison snapshot.
type ReviewRecord struct {
	ReviewResult
	AfterRepair  bool   `json:"afterRepair,omitempty"`
	NeedsFull    bool   `json:"needsFull,omitempty"`
	InputDigest  string `json:"inputDigest"`
	SourceDigest string `json:"sourceDigest"`
}

func (r *ReviewRecord) Passed() bool { return r.allows(false) }

func (r *ReviewRecord) allows(repaired bool) bool {
	return r.accepts(repaired, false)
}

func (r *ReviewRecord) accepts(repaired, content bool) bool {
	if r == nil || r.NeedsFull || r.InputDigest == "" || r.SourceDigest == "" {
		return false
	}
	if content && (r.Status == ReviewAdvisory || r.Status == ReviewUnavailable || r.Status == ReviewWaived && r.AfterRepair) {
		return true
	}
	improve := false
	for _, issue := range r.Issues {
		if strings.HasPrefix(issue, "[需改进]") {
			improve = true
		}
		if strings.HasPrefix(issue, "[必须修复]") {
			return false
		}
	}
	if improve {
		return repaired && r.AfterRepair && r.Status == ReviewImprove
	}
	return r.Status == ReviewPassed
}

// Hash the expanded source before shortening illustrations for the model
// or normalizing the program for publication.
func ReviewSourceDigest(src dynamicdata.Source) string {
	raw, err := json.Marshal(src)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// AuditFailure survives edits and replanning. Only a completed audit or new
// user input can change the streak.
type AuditFailure struct {
	Digest  string `json:"digest"`
	Count   int    `json:"count"`
	Summary string `json:"summary"`
}

type Build struct {
	IdeaIcon          string                        `json:"ideaIcon,omitempty"`
	FromIdea          bool                          `json:"fromIdea,omitempty"`
	ID                string                        `json:"id"`
	Brief             Brief                         `json:"brief"`
	InputSeq          int64                         `json:"inputSeq,omitempty"`
	Base              string                        `json:"base,omitempty"`
	StateDigest       string                        `json:"stateDigest,omitempty"`
	Ready             bool                          `json:"ready,omitempty"`
	Plan              *Plan                         `json:"plan,omitempty"`
	Defaults          dynamicdata.Definition        `json:"defaults,omitempty"`
	Question          *Exit                         `json:"question,omitempty"`
	Answer            string                        `json:"answer,omitempty"`
	DesignReviewed    bool                          `json:"designReviewed,omitempty"`
	EditsSinceAudit   int                           `json:"editsSinceAudit,omitempty"`
	LastEditID        string                        `json:"lastEditId,omitempty"`
	ResumeMessages    []string                      `json:"resumeMessages,omitempty"`
	AuditCallID       string                        `json:"auditCallId,omitempty"`
	AuditStep         int                           `json:"auditStep,omitempty"`
	CaptureDigest     string                        `json:"captureDigest,omitempty"`
	ReviewSources     map[string]dynamicdata.Source `json:"reviewSources,omitempty"`
	ContentReview     *ReviewRecord                 `json:"contentReview,omitempty"`
	SecurityReview    *ReviewRecord                 `json:"securityReview,omitempty"`
	IncompleteReviews int                           `json:"incompleteReviews,omitempty"`
	AuditDigest       string                        `json:"auditDigest,omitempty"`
	AuditFailure      *AuditFailure                 `json:"auditFailure,omitempty"`
	Images            []media.ModelImage            `json:"images,omitempty"`
	Diagnostics       json.RawMessage               `json:"diagnostics,omitempty"`
	Rejections        int                           `json:"rejections,omitempty"`
	Published         string                        `json:"published,omitempty"`
	Version           string                        `json:"version,omitempty"`

	// Pinned when Ready becomes true, shared with any clarification run.
	StylePreferences string `json:"stylePreferences,omitempty"`
}

// Only the leased builder folds inbox entries into its working brief. A
// restart may replay an entry saved before the runner committed its cursor.
func (b *Build) ApplyInput(seq int64, message string) {
	if seq <= b.InputSeq {
		return
	}
	b.InputSeq = seq
	b.Brief.Request += "\n" + message
	b.InvalidateAudit()
	b.resetCounters()
	b.ContentReview, b.SecurityReview, b.ReviewSources = nil, nil, nil
}

// A new run gets a fresh audit. Retain the last evidence for comparison,
// never a permission to publish or a narrower review of new instructions.
func (b *Build) Resume(message string) {
	if b.Question != nil && b.Answer == "" {
		b.Answer = message
	}
	b.ResumeMessages = append(b.ResumeMessages, message)
	b.InputSeq = 0
	b.AuditCallID, b.AuditStep, b.AuditDigest = "", 0, ""
	b.resetCounters()
	for _, r := range []*ReviewRecord{b.ContentReview, b.SecurityReview} {
		if r != nil {
			r.NeedsFull = true
		}
	}
}
func (b *Build) resetCounters() {
	b.IncompleteReviews, b.Rejections, b.AuditFailure = 0, 0, nil
}

func (b *Build) InvalidateAudit() {
	b.AuditCallID = ""
	b.AuditStep = 0
	b.CaptureDigest = ""
	b.AuditDigest = ""
	b.Images = nil
	b.Diagnostics = nil
}

func (b Build) Reviewed() bool {
	return b.AuditDigest != "" && b.ContentReview.accepts(b.Rejections == 1, true) && b.SecurityReview.allows(b.Rejections == 1) &&
		b.ContentReview.SourceDigest == b.SecurityReview.SourceDigest
}

type Exit struct {
	Status   string   `json:"status"`
	Summary  string   `json:"summary"`
	Notes    string   `json:"verification_notes"`
	Question string   `json:"question,omitempty"`
	Options  []string `json:"options,omitempty"`
	AppID    string   `json:"app_id,omitempty"`
	Version  string   `json:"version,omitempty"`
}

type BuildReceipt struct {
	ID       string `json:"build_id"`
	Accepted bool   `json:"accepted"`
	State    string `json:"state,omitempty"`
	Message  string `json:"message,omitempty"`
}
