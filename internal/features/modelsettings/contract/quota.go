package contract

import (
	"errors"
	"time"
)

var ErrInvalidKey = errors.New("密钥无效或没有访问权限")

type Quota struct {
	Status    string    `json:"status"`
	FetchedAt time.Time `json:"fetchedAt"`
	Windows   []Window  `json:"windows"`
	Reason    string    `json:"reason,omitempty"`
}
type Window struct {
	ID          string     `json:"id"`
	UsedPercent float64    `json:"usedPercent"`
	State       string     `json:"state"`
	ResetsAt    *time.Time `json:"resetsAt,omitempty"`
}

// Pause is identified by a public connection ID. Stamp is the configuration
// file modification time, never derived from credential bytes.
type Pause struct {
	Account     string
	Stamp, Next int64
	Delay       int64
}
