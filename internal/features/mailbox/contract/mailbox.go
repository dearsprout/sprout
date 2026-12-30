// Package contract contains the assistant mailbox ports. Credentials are
// accepted only in requests and never travel in Account, Incoming or Work.
package contract

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	chat "github.com/dearsprout/sprout/internal/features/chat/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

const Kind = workdata.KindMailbox
const HourlyLimit = 30
const ApprovalTTL = 5 * time.Minute
const AgentMail = "agentmail"
const PendingVerification = "pending_verification"

const (
	WithheldSensitive  = "邮件含敏感信息，已扣留"
	WithheldUnreadable = "邮件含敏感信息、过大或格式无法安全读取，已扣留"
	Quarantined        = "邮件资料未通过安全检查，已隔离"
)

var (
	ErrLogin             = errors.New("邮箱拒绝登录，请检查授权码和收发服务设置")
	ErrNetwork           = errors.New("暂时无法连接邮箱，请检查服务器和网络")
	ErrUnknown           = errors.New("发信结果不明，请到邮箱核对，系统不会重发")
	ErrConfig            = errors.New("请检查邮箱地址、授权码和加密设置")
	ErrSenderName        = errors.New("发件人名字最多 64 个字符，不能含换行或控制字符")
	ErrStale             = errors.New("邮箱或申请已变化，请刷新后再试")
	ErrSignupInput       = errors.New("请检查邮箱名和本人邮箱地址")
	ErrSignupTaken       = errors.New("这个邮箱名已被占用，请换一个")
	ErrSignupDomain      = errors.New("AgentMail 不接受这个邮箱域名，请换一个本人邮箱")
	ErrSignupUnknown     = errors.New("开通结果不明，请先检查网络和本人邮箱，再决定是否取消并重新开通")
	ErrSignupUnavailable = errors.New("暂时无法连接 AgentMail，请稍后再试")
	ErrSignupRejected    = errors.New("AgentMail 未接受开通申请，请检查本人邮箱和邮箱名")
	ErrSignupKey         = errors.New("开通凭据已失效，请取消后重新开通")
	ErrOTPFormat         = errors.New("请输入 6 位数字验证码")
	ErrOTPInvalid        = errors.New("验证码不正确，请重新输入")
	ErrOTPExpired        = errors.New("验证码已过期，请重新获取")
	ErrOTPLimit          = errors.New("验证次数已用完，请在验证码发出 24 小时后重新获取")
	ErrRateLimit         = errors.New("操作太频繁，请稍后再试")
)

type MailboxServer struct {
	Host       string `json:"host"`
	Port       int    `json:"port"`
	Encryption string `json:"encryption"`
}
type MailboxProvider struct {
	ID                 string `json:"id"`
	Name               string `json:"name"`
	Help               string `json:"help"`
	HelpURL            string `json:"helpUrl,omitempty"`
	Custom             bool   `json:"custom"`
	Signup             bool   `json:"signup,omitempty"`
	SenderVerification bool   `json:"senderVerification"`
}
type MailboxSettings struct {
	Address        string         `json:"address"`
	Provider       string         `json:"provider"`
	IMAP           *MailboxServer `json:"imap,omitempty"`
	SMTP           *MailboxServer `json:"smtp,omitempty"`
	OwnerAddresses []string       `json:"ownerAddresses"`
	SendApproval   string         `json:"sendApproval"`
}
type MailboxBind struct {
	MailboxSettings
	SenderName        string `json:"senderName,omitempty"`
	AuthorizationCode string `json:"authorizationCode"`
}
type MailboxSignup struct {
	Username   string `json:"username"`
	HumanEmail string `json:"humanEmail"`
}
type MailboxVerify struct {
	Code string `json:"code"`
}
type MailboxPatch struct {
	SenderName        *string   `json:"senderName,omitempty"`
	Paused            *bool     `json:"paused,omitempty"`
	OwnerAddresses    *[]string `json:"ownerAddresses,omitempty"`
	AuthorizationCode *string   `json:"authorizationCode,omitempty"`
	SendApproval      *string   `json:"sendApproval,omitempty"`
}
type MailboxState struct {
	MailboxSettings
	SenderName         string            `json:"senderName"`
	HumanEmail         string            `json:"humanEmail,omitempty"`
	State              string            `json:"state"`
	Delivery           string            `json:"delivery,omitempty"`
	LastSyncedAt       *time.Time        `json:"lastSyncedAt,omitempty"`
	ErrorCode          string            `json:"errorCode,omitempty"`
	Description        string            `json:"description"`
	SenderVerification bool              `json:"senderVerification"`
	VerificationNote   string            `json:"verificationNote,omitempty"`
	Providers          []MailboxProvider `json:"providers"`
}
type MailboxAttachment struct {
	Name            string `json:"name"`
	Type            string `json:"type"`
	Size            int64  `json:"size"`
	SizeApproximate bool   `json:"sizeApproximate"`
}
type MailboxSummary struct {
	ID          string    `json:"id"`
	Subject     string    `json:"subject"`
	Counterpart string    `json:"counterpart"`
	Outgoing    bool      `json:"outgoing"`
	Snippet     string    `json:"snippet"`
	ReceivedAt  time.Time `json:"receivedAt"`
	Source      string    `json:"source"`
	Status      string    `json:"status"`
	Reason      string    `json:"reason,omitempty"`
}
type MailboxPage struct {
	Items      []MailboxSummary `json:"items"`
	NextCursor string           `json:"nextCursor,omitempty"`
}
type MailboxMessage struct {
	ID          string              `json:"id"`
	MessageID   string              `json:"messageId,omitempty"`
	From        string              `json:"from"`
	Subject     string              `json:"subject"`
	ReceivedAt  time.Time           `json:"receivedAt"`
	Body        string              `json:"body"`
	Attachments []MailboxAttachment `json:"attachments"`
	Source      string              `json:"source"`
	Status      string              `json:"status"`
	Reason      string              `json:"reason,omitempty"`
	Result      string              `json:"result,omitempty"`
	ReplyStatus string              `json:"replyStatus,omitempty"`
	ReplyBody   string              `json:"replyBody,omitempty"`
	Retryable   bool                `json:"retryable"`
}
type MailboxApproval struct {
	ID        string    `json:"id"`
	MessageID string    `json:"messageId"`
	From      string    `json:"from"`
	To        string    `json:"to"`
	Subject   string    `json:"subject"`
	Body      string    `json:"body"`
	InReplyTo string    `json:"inReplyTo"`
	ExpiresAt time.Time `json:"expiresAt"`
	Revision  string    `json:"revision"`
}
type MailboxDecision struct {
	Revision string `json:"revision"`
	Decision string `json:"decision"`
}
type MailboxThread struct {
	ID               string            `json:"id"`
	Messages         []MailboxMessage  `json:"messages"`
	PendingApprovals []MailboxApproval `json:"pendingApprovals"`
}
type API interface {
	Status(context.Context) (MailboxState, error)
	Bind(context.Context, MailboxBind) (MailboxState, error)
	Signup(context.Context, MailboxSignup) (MailboxState, error)
	VerifySignup(context.Context, MailboxVerify) (MailboxState, error)
	ResendSignup(context.Context) (MailboxState, error)
	CancelSignup(context.Context) error
	Update(context.Context, MailboxPatch) (MailboxState, error)
	Unbind(context.Context) error
	Threads(context.Context, string, int) (MailboxPage, error)
	Thread(context.Context, string) (MailboxThread, error)
	Retry(context.Context, string, string) error
	Decide(context.Context, string, string, MailboxDecision) error
}

type Cursor struct{ Validity, Next uint32 }
type Account struct {
	MailboxSettings
	SenderName                               string
	HumanEmail                               string
	Key, Version, State, Delivery, ErrorCode string
	LastSyncedAt                             *time.Time
	Cursor
}
type Authentication struct {
	DMARC       string `json:"dmarc"`
	DMARCDomain string `json:"dmarc_domain"`
	DKIM        string `json:"dkim"`
	DKIMDomain  string `json:"dkim_domain"`
}
type Incoming struct {
	MailboxMessage
	UID                      uint32
	ReceivedHop, AuthResults string
	Authentication           Authentication
	Labels                   []string
	References               []string
	Auto                     bool
	Outer                    string
	Snippet                  string
}
type Reply struct {
	MailboxApproval
	References []string
}
type Inbox interface {
	Select() (Cursor, error)
	Delivery() string
	UIDs(uint32, uint32) ([]uint32, error)
	Read(uint32) (Incoming, error)
	Wait(context.Context) error
	Close()
}
type Driver interface {
	Providers() []MailboxProvider
	Signup(context.Context, Account) error
	HasSignup(Account) bool
	VerifySignup(context.Context, Account, string) error
	ResendSignup(context.Context, Account) error
	Verify(context.Context, Account, string) (Cursor, error)
	ForgetExcept(string) error
	Open(context.Context, Account) (Inbox, error)
	Send(context.Context, Account, Reply) error
}
type Store interface {
	EnsurePrimarySession(context.Context) (chat.Session, error)
	Account(context.Context) (Account, error)
	Configure(context.Context, string, Account) error
	SetSenderName(context.Context, string, string) error
	ClearMailbox(context.Context) error
	SyncMailbox(context.Context, Account, *Incoming) error
	AdvanceMailbox(context.Context, time.Time, int, bool) (bool, error)
	Threads(context.Context, string, int) (MailboxPage, error)
	Thread(context.Context, string) (MailboxThread, error)
	Retry(context.Context, string, string) error
	Consume(context.Context, string, string, MailboxDecision, Account, time.Time) (Reply, error)
	Sent(context.Context, string, string, string) error
}

func NormalizeSenderName(raw string) (string, error) {
	name := strings.TrimSpace(raw)
	if !utf8.ValidString(raw) || strings.IndexFunc(raw, unicode.IsControl) >= 0 || strings.ContainsAny(raw, "\u2028\u2029") || utf8.RuneCountInString(name) > 64 {
		return "", ErrSenderName
	}
	return name, nil
}

func Snippet(body string) string {
	text := []rune(strings.Join(strings.Fields(body), " "))
	return string(text[:min(len(text), 120)])
}

// Seal binds the exact public draft, including sender, recipient and reply
// target, to the approval opened by the client.
func (a MailboxApproval) Seal() string {
	a.Revision = ""
	raw, _ := json.Marshal(a)
	return fmt.Sprintf("%x", sha256.Sum256(raw))
}

type Context struct {
	Message MailboxMessage
	Prior   []MailboxMessage
}
type Outcome struct {
	Result string
	Draft  *MailboxApproval
}
