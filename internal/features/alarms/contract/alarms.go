package contract

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"
)

var (
	ErrNoPhone           = errors.New("当前没有连接 iPhone，无法设置系统闹钟。可以改用 cron.create 创建定时提醒。")
	ErrNoAuthorizedPhone = errors.New("没有已授权闹钟的 iPhone。请在 iPhone 上打开 Sprout 并允许使用闹钟。")
	ErrInstallation      = errors.New("iOS installation authentication failed")
	ErrAmbiguous         = errors.New("more than one alarm has this title; choose its alarm ID")
	uuid                 = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
)

func ValidID(id string) bool { return uuid.MatchString(id) }

type Authorization string

const (
	UnsupportedAuthorization Authorization = "unsupported"
	UnknownAuthorization     Authorization = "unknown"
	NotDetermined            Authorization = "notDetermined"
	Authorized               Authorization = "authorized"
	DeniedAuthorization      Authorization = "denied"
)

func (a Authorization) Valid() bool {
	switch a {
	case UnsupportedAuthorization, UnknownAuthorization, NotDetermined, Authorized, DeniedAuthorization:
		return true
	default:
		return false
	}
}

type Installation struct {
	ID            string        `json:"id"`
	Authorization Authorization `json:"alarmKitAuthorization"`
	UpdatedAt     time.Time     `json:"updatedAt"`
}

type Schedule struct {
	Kind     string    `json:"kind"`
	Seconds  int64     `json:"seconds,omitempty"`
	FireAt   time.Time `json:"fireAt,omitzero"`
	Hour     *int      `json:"hour,omitempty"`
	Minute   *int      `json:"minute,omitempty"`
	Weekdays []int     `json:"weekdays,omitempty"`
}

func (s Schedule) Validate(now time.Time) error {
	hasWeek := s.Hour != nil || s.Minute != nil || len(s.Weekdays) != 0
	switch s.Kind {
	case "timer":
		if s.Seconds >= 1 && s.Seconds <= 7*24*3600 && s.FireAt.IsZero() && !hasWeek {
			return nil
		}
	case "once":
		if s.Seconds == 0 && !hasWeek && s.FireAt.Year() <= 9999 && s.FireAt.After(now) {
			return nil
		}
	case "weekly":
		if s.Seconds == 0 && s.FireAt.IsZero() && s.Hour != nil && s.Minute != nil &&
			*s.Hour >= 0 && *s.Hour <= 23 && *s.Minute >= 0 && *s.Minute <= 59 && len(s.Weekdays) >= 1 && len(s.Weekdays) <= 7 {
			var seen [8]bool
			for _, day := range s.Weekdays {
				if day < 1 || day > 7 || seen[day] {
					return fmt.Errorf("weekdays must be distinct integers from 1 (Monday) to 7 (Sunday)")
				}
				seen[day] = true
			}
			return nil
		}
	}
	return fmt.Errorf("invalid timer, one-time alarm, or weekly alarm schedule")
}

func ValidTitle(title string) bool {
	return strings.TrimSpace(title) != "" && utf8.RuneCountInString(title) <= 80 &&
		utf8.ValidString(title) && !strings.ContainsFunc(title, unicode.IsControl)
}

type State string

const (
	Submitted             State = "submitted"
	Received              State = "received"
	AwaitingAuthorization State = "awaitingAuthorization"
	Scheduled             State = "scheduled"
	Cancelled             State = "cancelled"
	Denied                State = "denied"
	Unsupported           State = "unsupported"
	Failed                State = "failed"
	Expired               State = "expired"
	Unknown               State = "unknown"
)

func (s State) Final() bool {
	switch s {
	case Scheduled, Cancelled, Denied, Unsupported, Failed, Expired:
		return true
	default:
		return false
	}
}

const (
	Create = "create"
	Cancel = "cancel"
)

type Command struct {
	ID             string    `json:"id"`
	AlarmID        string    `json:"alarmId"`
	Revision       int64     `json:"revision"`
	Action         string    `json:"action"`
	Title          string    `json:"title"`
	Schedule       *Schedule `json:"schedule,omitempty"`
	State          State     `json:"state"`
	ExpiresAt      time.Time `json:"expiresAt"`
	UpdatedAt      time.Time `json:"updatedAt"`
	ExpectedFireAt time.Time `json:"expectedFireAt,omitzero"`
	ReconcileOnly  bool      `json:"reconcileOnly,omitempty"`
}

type Alarm struct {
	InstallationID    string        `json:"-"`
	NewCommand        bool          `json:"-"`
	ID                string        `json:"id"`
	Title             string        `json:"title"`
	Schedule          Schedule      `json:"schedule"`
	Revision          int64         `json:"revision"`
	CommandID         string        `json:"commandId"`
	Action            string        `json:"action"`
	State             State         `json:"state"`
	ExpectedFireAt    time.Time     `json:"expectedFireAt,omitzero"`
	LastConfirmed     *Confirmation `json:"lastConfirmed,omitempty"`
	NeedsVerification bool          `json:"needsVerification"`
	UpdatedAt         time.Time     `json:"updatedAt"`
}

type Confirmation struct {
	State          State     `json:"state"`
	Revision       int64     `json:"revision"`
	ExpectedFireAt time.Time `json:"expectedFireAt,omitzero"`
	UpdatedAt      time.Time `json:"updatedAt"`
}

type Receipt struct {
	Revision       int64     `json:"revision"`
	State          State     `json:"state"`
	ExpectedFireAt time.Time `json:"expectedFireAt,omitzero"`
}

func (r Receipt) Valid() bool {
	if r.Revision < 1 || (!r.ExpectedFireAt.IsZero() && (r.State != Scheduled || r.ExpectedFireAt.UTC().Year() < 1 || r.ExpectedFireAt.UTC().Year() > 9999)) {
		return false
	}
	switch r.State {
	case Received, AwaitingAuthorization, Scheduled, Cancelled, Denied, Unsupported, Failed, Expired, Unknown:
		return true
	default:
		return false
	}
}
