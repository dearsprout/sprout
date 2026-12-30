package contract

const (
	ApprovalSummary = "approval"
	ThreadSummary   = "thread"
	StepSummary     = "steps"
	FinishSummary   = "finish"
	BatchSize       = 6
)

// Observation fences a single model call. Indexes are local to this thread.
// A step can finish while another tool is still running in the same thread.
type Observation struct {
	RootID, Token, Phase, Kind string
	Input                      Input
	Approval                   ApprovalInput
}

// Only the five display facts are eligible for an approval observation.
type ApprovalInput struct {
	ID       string `json:"-"`
	Origin   string `json:"-"`
	Category string `json:"category"`
	Host     string `json:"host"`
	Summary  string `json:"summary"`
	Request  string `json:"request"`
	Task     string `json:"task"`
}

type Input struct {
	Request      string     `json:"request"`
	Title        string     `json:"title,omitempty"`
	Status       string     `json:"status,omitempty"`
	Progress     string     `json:"progress,omitempty"`
	StepCount    int        `json:"step_count,omitempty"`
	RecentTitles []string   `json:"recent_titles"`
	Steps        []Evidence `json:"steps,omitempty"`
	FinishStatus string     `json:"finish_status,omitempty"`
	Result       string     `json:"result,omitempty"`
}

type Evidence struct {
	Index   int64  `json:"index"`
	Section string `json:"section"`
	Title   string `json:"title"`
	Status  string `json:"status"`
	Detail  string `json:"detail"`
	Hash    string `json:"-"`
}

type Header struct {
	Title       string `json:"title"`
	Subtitle    string `json:"subtitle"`
	StatusTitle string `json:"status_title"`
}

type ActionText struct {
	Index    int64  `json:"index"`
	Title    string `json:"title"`
	Subtitle string `json:"subtitle"`
	Report   string `json:"report"`
}

type Finish struct {
	Message string `json:"finish_message"`
	Status  string `json:"finish_status"`
	Reason  string `json:"finish_status_reason"`
}

type Summary struct {
	Explanation string
	Header
	Actions []ActionText `json:"actions"`
	Finish
}
