package contract

import (
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
)

// Only CandidateInfo is projected to the conversation. Generation inputs are
// private to the compiler and the worker.
type CandidateInfo struct {
	ID      string `json:"candidate_id"`
	Title   string `json:"title"`
	Summary string `json:"summary"`
}

type Candidate struct {
	Assets CandidateAssets
	CandidateInfo
	Prompt, Species, Inspection string
	HasLimbs                    bool
	CreatedAt                   time.Time
	Position                    int
	Data, Thumbnail             []byte
}

type AvatarSlot struct {
	Replace    bool   `json:"replace,omitempty"`
	Failures   int    `json:"failures,omitempty"`
	Reason     string `json:"reason,omitempty"`
	Failed     bool   `json:"failed,omitempty"`
	Unchecked  bool   `json:"unchecked,omitempty"`
	Correction string `json:"correction,omitempty"`
}

type AvatarJob struct {
	ID, CandidateID, Status, Species string
	HasLimbs                         bool
	RetryAt                          int64
	Slots                            [ImageCount]AvatarSlot
	Assets                           CandidateAssets
	Motion                           MotionPlan
}

// Both array orders are persistent. Append new images after the original five.
const (
	DarkImage = iota
	WorkingImage
	WorkingDarkImage
	MakingImage
	MilestoneImage
	PortraitImage
	WakingImage
	ImageCount
)

const (
	Idle = iota
	Waking
	Working
	Making
	Milestone
	VideoCount
)

func VideoNames() [VideoCount]string {
	return [...]string{"idle", "waking", "working", "making_something", "milestone_level_up"}
}

// A replacement advances the recipe of just the published video and its still.
const MotionRecipe = 3

type MotionFile struct {
	Recipe       int `json:",omitempty"`
	Video, Frame string
}

type CandidateAssets struct {
	Images       [ImageCount]string
	ImageRecipes [ImageCount]int
	Light, Dark  [VideoCount]MotionFile
}

type VideoSlot struct {
	// Pin the source of a billable submission across restarts and upgrades.
	Frame                  string `json:",omitempty"`
	Recipe                 int    `json:",omitempty"`
	Status, TaskID, Reason string
	Limits, Attempts       int
}

type MotionPlan struct {
	NoticeID string `json:"notice_id,omitempty"`
	Origin   string `json:"origin,omitempty"`
	Outcome  string `json:"outcome,omitempty"`
	Profile  media.VideoProfile
	Videos   [VideoCount]VideoSlot
}
