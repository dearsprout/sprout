package http

import (
	"time"

	activitydata "github.com/dearsprout/sprout/internal/features/activity/contract"
)

// Keep the HTTP representation separate from the persisted presentation
// records and event journal. A field rename must not invalidate past events.
type ActivityCurrent struct {
	Kind    string    `json:"kind"`
	Label   string    `json:"label"`
	Tool    string    `json:"tool,omitempty"`
	Phase   string    `json:"phase,omitempty"`
	Started time.Time `json:"startedAt"`
	Last    time.Time `json:"lastActivityAt"`
}
type ActivityThread struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Subtitle           string `json:"subtitle"`
	StatusTitle        string `json:"statusTitle"`
	Icon               string `json:"icon"`
	Status             string `json:"status"`
	FinishStatus       string `json:"finishStatus,omitempty"`
	FinishStatusReason string `json:"finishStatusReason,omitempty"`
	FinishMessage      string `json:"finishMessage,omitempty"`
	CreatedAt          string `json:"createdAt"`
	FinishedAt         string `json:"finishedAt,omitempty"`
}

type ActivitySection struct {
	Current *ActivityCurrent `json:"current,omitempty"`
	Key     string           `json:"sectionKey"`
	Title   string           `json:"sectionTitle"`
	Order   int              `json:"sectionOrder"`
	Status  string           `json:"status"`
}

type ActivityAction struct {
	ID           string `json:"id"`
	Index        int64  `json:"actionIndex"`
	Seq          int64  `json:"actionSeq"`
	AgentID      string `json:"agentId,omitempty"`
	Icon         string `json:"icon"`
	Title        string `json:"title"`
	Subtitle     string `json:"subtitle"`
	Status       string `json:"status"`
	CreatedAt    string `json:"createdAt"`
	SectionKey   string `json:"sectionKey"`
	SectionTitle string `json:"sectionTitle"`
	SectionOrder int    `json:"sectionOrder"`
}

type ActivityDetails struct {
	Thread         ActivityThread    `json:"thread"`
	Sections       []ActivitySection `json:"sections"`
	Actions        []ActivityAction  `json:"actions"`
	ActionsLazy    bool              `json:"actionsLazy"`
	ActionCount    int               `json:"actionCount"`
	NextCursor     string            `json:"nextCursor,omitempty"`
	ActionsBaseSeq int64             `json:"actionsBaseSeq"`
}

type ActivityRecord struct {
	SessionID    string          `json:"sessionId"`
	SessionTitle string          `json:"sessionTitle"`
	SessionKind  string          `json:"sessionKind"`
	ID           string          `json:"id"`
	Type         string          `json:"type"`
	Timestamp    string          `json:"createdAt"`
	Title        string          `json:"title"`
	Subtitle     string          `json:"subtitle"`
	StatusTitle  string          `json:"statusTitle"`
	Status       string          `json:"status"`
	Details      ActivityDetails `json:"details"`
}

type ActivityList struct {
	Seq        int64            `json:"seq"`
	Activities []ActivityRecord `json:"activities"`
	NextCursor string           `json:"nextCursor,omitempty"`
}

type ActivityPage struct {
	Actions        []ActivityAction `json:"actions"`
	ActionCount    int              `json:"actionCount"`
	NextCursor     string           `json:"nextCursor,omitempty"`
	ActionsBaseSeq int64            `json:"actionsBaseSeq"`
}

type ActivityReport struct {
	Action         ActivityAction `json:"action"`
	Text           string         `json:"report"`
	NextCursor     string         `json:"nextCursor,omitempty"`
	ActionsBaseSeq int64          `json:"actionsBaseSeq"`
}

// Only activity.updated carries a thread delta. Directory notifications never
// include approval content, browser state or a deleted session's title.
type ActivityUpdate struct {
	IncomingID   string `json:"incomingId,omitempty"`
	Status       string `json:"status,omitempty"`
	ExpiresAt    string `json:"expiresAt,omitempty"`
	MailThreadID string `json:"mailThreadId,omitempty"`
	Seq          int64  `json:"seq"`
	Kind         string `json:"kind"`
	SessionID    string `json:"sessionId"`
	SessionTitle string `json:"sessionTitle,omitempty"`
	SessionKind  string `json:"sessionKind,omitempty"`
	ApprovalID   string `json:"approvalId,omitempty"`
	RunID        string `json:"runId,omitempty"`
	*ActivityDelta
}

func (u ActivityUpdate) EventName() string { return u.Kind }

type ActivityDelta struct {
	Code           string            `json:"code,omitempty"`
	Error          string            `json:"error,omitempty"`
	ActionCount    int               `json:"actionCount"`
	ActivityID     string            `json:"activityId"`
	Thread         *ActivityThread   `json:"thread,omitempty"`
	Sections       []ActivitySection `json:"sections"`
	ActionsUpdate  []ActivityAction  `json:"actionsUpdate"`
	ActionsRemoved []string          `json:"actionsRemoved"`
	ActionsBaseSeq int64             `json:"actionsBaseSeq"`
}

func activitySections(src []activitydata.Section) []ActivitySection {
	out := make([]ActivitySection, len(src))
	for i, v := range src {
		out[i] = ActivitySection{(*ActivityCurrent)(v.Current), v.Key, v.Title, v.Order, v.Status}
	}
	return out
}
func activityActions(src []activitydata.Action) []ActivityAction {
	out := make([]ActivityAction, len(src))
	for i, v := range src {
		out[i] = ActivityAction(v)
	}
	return out
}
func activityRecord(v activitydata.Record) ActivityRecord {
	d := v.Details
	return ActivityRecord{v.SessionID, v.SessionTitle, v.SessionKind, v.ID, v.Type, v.Timestamp, v.Title, v.Subtitle, v.StatusTitle, v.Status, ActivityDetails{
		ActivityThread(d.Thread), activitySections(d.Sections), activityActions(d.Actions), d.Lazy, d.Count, d.NextCursor, d.Seq}}
}
func activityUpdates(src []activitydata.Update) []ActivityUpdate {
	out := make([]ActivityUpdate, len(src))
	for i, v := range src {
		u := ActivityUpdate{v.IncomingID, v.Status, v.ExpiresAt, v.MailThreadID, v.Seq, v.Kind, v.SessionID, v.SessionTitle, v.SessionKind, v.ApprovalID, v.RunID, nil}
		if d := v.Delta; d != nil {
			u.ActivityDelta = &ActivityDelta{ActionCount: d.Count, ActivityID: d.ActivityID, Thread: (*ActivityThread)(d.Thread), Sections: activitySections(d.Sections), ActionsUpdate: activityActions(d.Actions), ActionsRemoved: nonnil(d.Removed), ActionsBaseSeq: d.Base}
			if d.Refresh {
				u.Code = "activity_refresh_required"
				u.Error = errorText(u.Code)
			}
		}
		out[i] = u
	}
	return out
}
