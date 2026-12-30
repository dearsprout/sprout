package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"time"
	"unicode/utf8"
)

type ConnectionField struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	Placeholder string `json:"placeholder"`
	Kind        string `json:"kind"`
}
type ConnectionForm struct {
	HelpURL   string            `json:"helpUrl,omitempty"`
	HelpLabel string            `json:"helpLabel,omitempty"`
	Steps     []string          `json:"steps,omitzero"`
	Fields    []ConnectionField `json:"fields,omitzero"`
}
type ConnectionVariant struct {
	ID    string `json:"id"`
	Label string `json:"label"`
	ConnectionForm
}
type Connection struct {
	SignInType string `json:"signInType,omitempty"`
	Type       string `json:"type"`
	Capability string `json:"capability,omitempty"`
	Label      string `json:"label,omitempty"`
	Note       string `json:"note,omitempty"`
	ConnectionForm
	Variants []ConnectionVariant `json:"variants,omitempty"`
}
type CredentialInput struct {
	Variant string            `json:"variant,omitempty"`
	Fields  map[string]string `json:"fields"`
}
type SignIn struct {
	Code      string    `json:"code,omitempty"`
	ID        string    `json:"id"`
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expiresAt"`
}
type SignInStatus struct {
	State string `json:"state"`
}

var (
	ErrCredentialRejected  = errors.New("连接码无效，请重新复制后再试")
	ErrProviderUnreachable = errors.New("暂时连不上这项服务，请稍后再试")
	ErrMusicRuntime        = errors.New("Sprout 服务找不到可用的 Node.js，无法连接网易云音乐。请检查 Node.js 安装和服务的 PATH。")
	ErrDeviceConflict      = errors.New("设备能力未启用或请求已过期")
	ErrNoIPhone            = errors.New("当前没有连接 iPhone，无法使用此连接器。请改用其他可用方式。")
	ErrOffline             = errors.New("需要打开手机上的 Sprout")
	ErrConnect             = errors.New("请先调用 connector.connect，传入这个连接器的 connector_id，让用户在连接卡片中完成连接")
	ErrRateLimit           = errors.New("这项服务暂时限制了请求次数，请稍后再试")
	ErrParcelPhone         = errors.New("请向用户询问收件人或寄件人的手机号，再用 phone 查询。")
	ErrParcelBalance       = errors.New("快递100 余额或可用额度不足，请在快递100查看套餐或充值。")
	ErrMailUnknown         = errors.New("邮件发送结果未知，请先核对发件记录，不要自动重发。")
	ErrDeviceUnknown       = errors.New("手机上的操作结果未知，请先查询确认，再决定是否重试。不要自动重发。")
	ErrQuota               = errors.New("知乎这项服务今天的免费额度已用完，请明天再试")
)

type DeviceCapability struct {
	Capability    string     `json:"capability"`
	Authorization string     `json:"authorization"`
	Enabled       bool       `json:"enabled"`
	UpdatedAt     time.Time  `json:"updatedAt"`
	Installation  string     `json:"-"`
	SyncedAt      *time.Time `json:"-"`
}

func (d DeviceCapability) Valid() bool {
	return slices.Contains([]string{"calendar", "reminders", "maps"}, d.Capability) && slices.Contains([]string{"notDetermined", "authorized", "denied", "restricted"}, d.Authorization)
}
func (d DeviceCapability) Available() bool {
	return d.Enabled && (d.Capability == "maps" || d.Authorization == "authorized")
}

type DeviceStore interface {
	HasIOSInstallation(context.Context) (bool, error)
	DeviceCapabilities(context.Context, string, string) ([]DeviceCapability, error)
	PutDeviceCapability(context.Context, DeviceCapability) (DeviceCapability, error)
	DisconnectDevices(context.Context, string) error
	PutDeviceSnapshot(context.Context, string, string, time.Time, json.RawMessage) (time.Time, error)
	DeviceSnapshot(context.Context, string, string) (json.RawMessage, time.Time, error)
	LocalPermissions(context.Context, string) (string, map[string]string, error)
	SaveLocalPermissions(context.Context, string, string, string, map[string]string) error
}

type DeviceRequest struct {
	ID         string          `json:"id"`
	Capability string          `json:"capability"`
	Operation  string          `json:"operation"`
	Input      json.RawMessage `json:"input"`
	Write      bool            `json:"write"`
	ExpiresAt  time.Time       `json:"expiresAt"`
}
type DeviceResult struct {
	Status  string          `json:"status"`
	Output  json.RawMessage `json:"output,omitempty"`
	Message string          `json:"message,omitempty"`
}

type DeviceList struct {
	ID       string `json:"id"`
	Title    string `json:"title"`
	Writable bool   `json:"writable"`
}
type Event struct {
	ID         string `json:"id"`
	CalendarID string `json:"calendarId"`
	Calendar   string `json:"calendar"`
	Title      string `json:"title"`
	Start      string `json:"start"`
	End        string `json:"end"`
	AllDay     bool   `json:"allDay"`
	Location   string `json:"location,omitempty"`
	Notes      string `json:"notes,omitempty"`
	URL        string `json:"url,omitempty"`
	Recurring  bool   `json:"recurring"`
	Writable   bool   `json:"writable"`
}
type Reminder struct {
	ID          string `json:"id"`
	ListID      string `json:"listId"`
	List        string `json:"list"`
	Title       string `json:"title"`
	Due         string `json:"due,omitempty"`
	DueHasTime  bool   `json:"dueHasTime"`
	Notes       string `json:"notes,omitempty"`
	Priority    int    `json:"priority"`
	Completed   bool   `json:"completed"`
	CompletedAt string `json:"completedAt,omitempty"`
	Recurring   bool   `json:"recurring"`
	Writable    bool   `json:"writable"`
}
type DeviceSnapshot struct {
	GeneratedAt time.Time    `json:"generatedAt"`
	RangeStart  string       `json:"rangeStart"`
	RangeEnd    string       `json:"rangeEnd"`
	Calendars   []DeviceList `json:"calendars"`
	Events      []Event      `json:"events"`
	Lists       []DeviceList `json:"lists"`
	Reminders   []Reminder   `json:"reminders"`
}

func deviceDate(s string, dateOnly bool) (time.Time, bool) {
	layout := time.RFC3339
	if dateOnly {
		layout = time.DateOnly
	}
	t, err := time.Parse(layout, s)
	return t, err == nil
}
func validInterval(start, end string, allDay bool) bool {
	a, ok := deviceDate(start, allDay)
	b, ok2 := deviceDate(end, allDay)
	return ok && ok2 && !b.Before(a)
}
func validIDText(s string) bool {
	return strings.TrimSpace(s) != "" && len(s) <= 2048 && !strings.ContainsRune(s, 0)
}
func (e Event) valid() bool {
	return validIDText(e.ID) && validIDText(e.CalendarID) && validInterval(e.Start, e.End, e.AllDay) && utf8.RuneCountInString(e.Notes) <= 1000
}
func (r Reminder) valid() bool {
	_, due := deviceDate(r.Due, !r.DueHasTime)
	_, done := deviceDate(r.CompletedAt, false)
	return validIDText(r.ID) && validIDText(r.ListID) && (r.Due == "" || due) && (r.CompletedAt == "" || done) && utf8.RuneCountInString(r.Notes) <= 1000 && slices.Contains([]int{0, 1, 5, 9}, r.Priority)
}
func ParseDeviceSnapshot(cap string, raw json.RawMessage) (DeviceSnapshot, error) {
	var v DeviceSnapshot
	d := json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&v) != nil || v.GeneratedAt.IsZero() {
		return v, ErrInvalidInvocation
	}
	switch cap {
	case "calendar":
		if v.Events == nil || v.Calendars == nil || v.Lists != nil || v.Reminders != nil || len(v.Events) > 1000 || !validInterval(v.RangeStart, v.RangeEnd, len(v.RangeStart) == 10) {
			return v, ErrInvalidInvocation
		}
		for _, e := range v.Events {
			if !e.valid() {
				return v, ErrInvalidInvocation
			}
		}
	case "reminders":
		if v.Lists == nil || v.Reminders == nil || v.Events != nil || v.Calendars != nil || v.RangeStart != "" || v.RangeEnd != "" || len(v.Reminders) > 1000 {
			return v, ErrInvalidInvocation
		}
		for _, r := range v.Reminders {
			if r.Completed || !r.valid() {
				return v, ErrInvalidInvocation
			}
		}
	default:
		return v, ErrInvalidInvocation
	}
	for _, lists := range [][]DeviceList{v.Lists, v.Calendars} {
		for _, l := range lists {
			if !validIDText(l.ID) {
				return v, ErrInvalidInvocation
			}
		}
	}
	return v, nil
}
