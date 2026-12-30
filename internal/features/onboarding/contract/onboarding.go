package contract

import workdata "github.com/dearsprout/sprout/internal/features/work/contract"

// Onboarding work is created only by the server, never by a public chat submission.
const OnboardingTourWorkKind = workdata.KindOnboardingTour

type OnboardingInput struct {
	Variant  string `json:"variant,omitempty"`
	Locale   string `json:"locale,omitempty"`
	TimeZone string `json:"timezone,omitempty"`
	WorkID   string `json:"workId,omitempty"`
}

type Onboarding struct {
	SessionID string `json:"sessionId"`
	Phase     string `json:"phase"`
	Variant   string `json:"variant"`
	Locale    string `json:"locale"`
	TimeZone  string `json:"timezone"`
	Revision  int64  `json:"revision"`
	WorkID    string `json:"workId,omitempty"`
	WorkState string `json:"workState,omitempty"`
	Reason    string `json:"reason,omitempty"`
	Execution string `json:"execution"`
}

// OnboardingTurn is an immutable, server-authored work input. Copy is quoted
// background-worker output; it never grants tool authority to the root agent.
type OnboardingTurn struct {
	TimeZone   string `json:"timezone,omitempty"`
	Locale     string `json:"locale"`
	NameKnown  bool   `json:"nameKnown,omitempty"`
	Copy       string `json:"copy,omitempty"`
	UserCursor int64  `json:"userCursor,omitempty"`
}

// Capabilities exposes only role availability and public display names.
type Capabilities struct {
	Image      bool     `json:"image"`
	Speech     bool     `json:"speech"`
	Call       bool     `json:"call"`
	Synthesis  bool     `json:"synthesis"`
	Video      bool     `json:"video"`
	Connectors []string `json:"connectors"`
	Missing    []string `json:"missing"`
}
