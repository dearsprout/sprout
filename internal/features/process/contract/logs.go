package contract

import "time"

type LogQuery struct {
	Source, Level, Keyword, CallID, WorkID, SessionID string
	Start, End                                        time.Time
	Limit                                             int
}
type LogRecord struct {
	Time  time.Time `json:"time"`
	Level string    `json:"level"`
	Text  string    `json:"text"`
}
type LogPage struct {
	Start          time.Time   `json:"start"`
	End            time.Time   `json:"end"`
	ScanIncomplete bool        `json:"scan_incomplete,omitempty"`
	Message        string      `json:"message,omitempty"`
	Source         string      `json:"source"`
	Records        []LogRecord `json:"records"`
	Truncated      bool        `json:"truncated"`
}
