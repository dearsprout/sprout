package contract

import (
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
	"time"
)

type TimeZone struct {
	TimeZone  string    `json:"timeZone"`
	Source    string    `json:"source"`
	Revision  int64     `json:"revision"`
	UpdatedAt time.Time `json:"updatedAt"`
}

func ValidateTimeZone(zone string) error {
	if zone == "" || zone == "Local" || len(zone) > 100 || strings.TrimSpace(zone) != zone {
		return recorderr.ErrInvalid
	}
	if _, err := time.LoadLocation(zone); err != nil {
		return recorderr.ErrInvalid
	}
	return nil
}
