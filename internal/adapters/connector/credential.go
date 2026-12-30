package connector

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	"github.com/dearsprout/sprout/internal/adapters/connector/mail"
	"github.com/dearsprout/sprout/internal/adapters/connector/services"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type provider struct {
	id string
	*auth.Account
	service services.Client
	mail    mail.Client
	calls   sync.Mutex
	signIn  *auth.Attempt
}

func (z *provider) status() (Status, error) {
	z.Mu.Lock()
	defer z.Mu.Unlock()
	v, err := z.File.Load()
	return Status{Available: err == nil, RemoteConnected: v.Secret != "" && (z.id != "netease_music" || len(v.Session) != 0), RemoteNeedsReauth: v.NeedsReauth, credentialRevision: v.Revision}, nil
}
func (z *provider) disconnect() error {
	z.Mu.Lock()
	defer z.Mu.Unlock()
	z.cancelSignInLocked()
	if z.id == "netease_music" {
		v, err := z.File.Load()
		if err != nil || v.Secret == "" {
			return err
		}
		v.Session = nil
		v.NeedsReauth = false
		v.Revision = auth.NewID()
		return z.File.Save(v)
	}
	if err := os.Remove(string(z.File)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return cc.ErrUnavailable
	}
	return nil
}

func (p *provider) connection(configured bool) cc.Connection {
	c := cc.Connection{Type: "credential", ConnectionForm: cc.ConnectionForm{Steps: []string{}, HelpLabel: "去获取连接码", Fields: []cc.ConnectionField{{ID: "code", Label: "连接码", Placeholder: "粘贴完整的连接码", Kind: "secret"}}}}
	switch p.id {
	case "zhihu":
		c.HelpURL = "https://developer.zhihu.com/profile"
		c.Steps = []string{"打开知乎个人中心，登录你要连接的账号。", "复制页面上的 Access Secret，回到这里粘贴。"}
	case "weread":
		c.HelpURL = "https://weread.qq.com/r/weread-skills"
		c.Steps = []string{"打开微信读书，选择「快速配置」并登录。", "复制以 wrk- 开头的连接码，回到这里粘贴。"}
	case "kuaidi100":
		c.HelpURL = "https://api.kuaidi100.com/home"
		c.Steps = []string{"进入快递100开放平台，登录后打开账号信息。", "复制授权码（Key），回到这里粘贴。"}
		c.Note = "可免费试用 100 单，超出后按平台规则计费。这里仅检查格式，首次查询时确认是否有效。"
	case "ctrip":
		c.HelpURL = "https://www.ctrip.com/wendao/openclaw"
		c.Steps = []string{"登录携程问道，申请并复制连接码。", "回到这里粘贴。连接时会用一条不含个人信息的旅行问题验证。"}
	case "mail":
		c.ConnectionForm = cc.ConnectionForm{Steps: []string{}, Fields: []cc.ConnectionField{}}
		c.Variants = mail.Variants()
		c.Note = "请勿填写邮箱登录密码。收发邮件均使用加密连接。"
	case "netease_music":
		if configured {
			return cc.Connection{Type: "sign_in", Label: "用网易云音乐登录", ConnectionForm: cc.ConnectionForm{Steps: []string{"用网易云音乐扫一扫，或在手机上打开登录链接。", "在手机上确认登录，再回到这里。"}}}
		}
		c.HelpURL = "https://developer.music.163.com/st/developer/apply/account?type=INDIVIDUAL"
		c.HelpLabel = "去网易云音乐开通"
		c.Steps = []string{"以个人开发者身份入驻网易云音乐开放平台，按提示完成认证。", "初始化应用，复制应用 ID 和配套私钥。保存后还需登录网易云音乐。"}
		c.Fields = []cc.ConnectionField{{ID: "appId", Label: "应用 ID", Placeholder: "填写应用 ID", Kind: "text"}, {ID: "privateKey", Label: "私钥", Placeholder: "粘贴完整的私钥", Kind: "multiline"}}
	}
	return c
}

func (c *Catalog) provider(id string) *provider {
	if c.local == nil {
		return nil
	}
	return c.local.providers[id]
}

func (c *Catalog) SetCredential(ctx context.Context, id string, in cc.CredentialInput) (cc.Entry, error) {
	if r := c.cliFor(id); r != nil {
		if err := r.SubmitSecret(ctx, in); err != nil {
			return cc.Entry{}, err
		}
		return c.Get(ctx, id)
	}
	p := c.provider(id)
	if p == nil {
		return cc.Entry{}, cc.ErrNotFound
	}
	form := p.connection(false)
	fields := form.Fields
	if in.Variant != "" {
		fields = nil
		for _, v := range form.Variants {
			if v.ID == in.Variant {
				fields = v.Fields
				break
			}
		}
	}
	if len(fields) == 0 || len(in.Fields) != len(fields) {
		return cc.Entry{}, auth.Rejected("请选择对应服务，并填写所有连接资料")
	}
	values := map[string]string{}
	for _, field := range fields {
		value := strings.TrimSpace(in.Fields[field.ID])
		if value == "" || len(value) > 4096 || strings.ContainsRune(value, 0) {
			return cc.Entry{}, auth.Rejected("请检查" + field.Label + "是否完整")
		}
		values[field.ID] = value
	}
	v := auth.Credential{Revision: auth.NewID(), Variant: in.Variant, Secret: values["code"], Address: values["email"], AppID: values["appId"]}
	if id == "netease_music" {
		v.Secret = values["privateKey"]
	} else {
		if id == "mail" {
			v.Secret = strings.ReplaceAll(v.Secret, " ", "")
		}
		if v.Secret == "" || strings.IndexFunc(v.Secret, func(r rune) bool { return r <= 32 || r >= 127 }) >= 0 {
			return cc.Entry{}, cc.ErrCredentialRejected
		}
	}
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	var err error
	switch id {
	case "zhihu":
		_, err = p.service.Quota(ctx, v.Secret)
	case "weread":
		err = p.service.VerifyReader(ctx, v.Secret)
	case "ctrip":
		_, err = p.service.Travel(ctx, v.Secret, "上海有哪些博物馆？请列举一个。")
	case "kuaidi100":
		if len(v.Secret) < 8 {
			return cc.Entry{}, cc.ErrCredentialRejected
		}
	case "mail":
		err = p.mail.Verify(ctx, v)
	case "netease_music":
		err = p.service.VerifyMusic(ctx, v)
	default:
		return cc.Entry{}, cc.ErrNotFound
	}
	if errors.Is(err, cc.ErrCredentialRejected) || errors.Is(err, cc.ErrMusicRuntime) {
		return cc.Entry{}, err
	}
	if err != nil || ctx.Err() != nil {
		return cc.Entry{}, cc.ErrProviderUnreachable
	}
	p.Mu.Lock()
	err = p.File.Save(v)
	if err == nil {
		p.cancelSignInLocked()
	}
	p.Mu.Unlock()
	if err != nil {
		return cc.Entry{}, err
	}
	return c.Get(ctx, id)
}

func (p *provider) invoke(ctx context.Context, in packageCommand) (json.RawMessage, error) {
	// Serialize shared quotas, duplicate parcel lookups and music session refreshes.
	p.calls.Lock()
	defer p.calls.Unlock()
	p.Mu.Lock()
	v, err := p.File.Load()
	p.Mu.Unlock()
	if err != nil || v.NeedsReauth || v.Revision != in.credentialRevision || v.Secret == "" {
		return nil, cc.ErrConnect
	}
	timeout := 30 * time.Second
	if p.id == "mail" {
		timeout = mail.Timeout
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	if ctx.Err() != nil {
		return nil, cc.ErrProviderUnreachable
	}
	var raw json.RawMessage
	cmd := services.Command{Command: in.Command, Method: in.Method, Arguments: in.Arguments}
	switch p.id {
	case "zhihu":
		raw, err = p.service.Zhihu(ctx, cmd, v)
	case "weread":
		raw, err = p.service.ReadBooks(ctx, cmd, v.Secret)
	case "ctrip":
		var a struct{ Query string }
		_ = json.Unmarshal(in.Arguments, &a)
		raw, err = p.service.Travel(ctx, v.Secret, a.Query)
	case "kuaidi100":
		raw, err = p.service.Parcel(ctx, cmd, v)
	case "mail":
		raw, err = p.mail.Invoke(ctx, mail.Command{Command: in.Command, Method: in.Method, Arguments: in.Arguments, Plan: in.mailPlan}, v)
		err = mail.Failure(err)
	case "netease_music":
		raw, err = p.service.Playlist(ctx, cmd, &v)
	default:
		return nil, cc.ErrNotFound
	}
	p.Mu.Lock()
	defer p.Mu.Unlock()
	current, e := p.File.Load()
	if e != nil || current.Revision != v.Revision {
		if !strings.HasSuffix(in.Method, ".read") {
			return nil, cc.ErrInvocationUnknown
		}
		return nil, cc.ErrConnect
	}
	if errors.Is(err, cc.ErrCredentialRejected) {
		if p.id == "netease_music" {
			return nil, p.rejectMusicLocked()
		}
		v.NeedsReauth = true
		if e := p.File.Save(v); e != nil {
			return nil, e
		}
		return nil, cc.ErrConnect
	}
	if err != nil {
		return nil, err
	}
	if echo, e := guard.ContainsSecret(raw, v.Secret); e != nil || echo || len(raw) > 128<<10 {
		if !strings.HasSuffix(in.Method, ".read") {
			return nil, errors.Join(cc.ErrInvocationUnknown, cc.ErrResponseWithheld)
		}
		return nil, cc.ErrResponseWithheld
	}
	return raw, nil
}
