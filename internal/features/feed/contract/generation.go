package contract

import "time"

const (
	TriggerBriefChanged = "brief_changed"
	TriggerVisit        = "visit"
)

type ScheduleSlot struct {
	Lane     string    `json:"lane"`
	Policy   string    `json:"policy"`
	OpensAt  time.Time `json:"opensAt"`
	ClosesAt time.Time `json:"closesAt"`
	Status   string    `json:"status"`
	Reason   string    `json:"reason,omitempty"`
}

type PostStats struct {
	Total    int    `json:"total"`
	Today    int    `json:"today"`
	FirstDay string `json:"firstDay,omitempty"`
	LastDay  string `json:"lastDay,omitempty"`
	TimeZone string `json:"timeZone"`
}

// PostCounts holds the publication times and counts from one visible-post query.
type PostCounts struct {
	Total, Today int
	First, Last  time.Time
}

func (s Schedule) PostStats(now time.Time, count func(from, until time.Time) (PostCounts, error)) (PostStats, error) {
	location, err := scheduleLocation(s.TimeZone)
	if err != nil {
		return PostStats{}, err
	}
	year, month, day := now.In(location).Date()
	start := time.Date(year, month, day, 0, 0, 0, 0, location)
	end := time.Date(year, month, day+1, 0, 0, 0, 0, location)
	counts, err := count(start, end)
	if err != nil {
		return PostStats{}, err
	}
	stats := PostStats{Total: counts.Total, Today: counts.Today, TimeZone: s.TimeZone}
	if counts.Total > 0 {
		stats.FirstDay = counts.First.In(location).Format(time.DateOnly)
		stats.LastDay = counts.Last.In(location).Format(time.DateOnly)
	}
	return stats, nil
}

type Status struct {
	Schedule             Schedule      `json:"schedule"`
	Posts                PostStats     `json:"posts"`
	GenerationPaused     bool          `json:"generationPaused,omitempty"`
	LastScheduleSlot     *ScheduleSlot `json:"lastScheduleSlot,omitempty"`
	ManagementAvailable  bool          `json:"managementAvailable,omitempty"`
	WireAvailable        bool          `json:"wireAvailable,omitempty"`
	Revision             int64         `json:"revision"`
	RefreshInProgress    bool          `json:"refreshInProgress"`
	ActiveRun            *Run          `json:"activeRun,omitempty"`
	LatestRun            *Run          `json:"latestRun,omitempty"`
	PendingBriefRevision *int64        `json:"pendingBriefRevision,omitempty"`
	NextScheduledAt      *time.Time    `json:"nextScheduledAt,omitempty"`
}

type Visit struct {
	Admitted bool   `json:"admitted"`
	Reason   string `json:"reason,omitempty"`
	Run      *Run   `json:"run,omitempty"`
	Replayed bool   `json:"-"`
}

func (s Schedule) VisitDay(now time.Time) (string, error) {
	location, err := scheduleLocation(s.TimeZone)
	if err != nil {
		return "", err
	}
	return now.In(location).Format(time.DateOnly), nil
}
