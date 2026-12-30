package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	models "github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	prompt "github.com/dearsprout/sprout/internal/features/prompts/contract"
	a "github.com/dearsprout/sprout/internal/features/roles/contract"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	w "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
	"github.com/dearsprout/sprout/internal/shared/record"
)

type Browser interface {
	BrowserItem() setup.Item
	InstallBrowser(context.Context) setup.Item
}
type HTTPS interface {
	HTTPSStatus() setup.HTTPSStatus
	SetHTTPS(context.Context, bool) (setup.HTTPSStatus, error)
}
type Service struct {
	HTTPS   HTTPS
	Browser Browser
	Models  *models.Service
	Store   interface {
		WaitForConnector(context.Context, w.Work, string, string) error
		PendingInstalls(context.Context) ([]setup.InstallWait, error)
		ResumeInstallChat(context.Context, setup.InstallWait) error
	}
	Programs interface {
		Programs() []setup.Program
		List(context.Context) ([]cc.Entry, error)
		Install(context.Context, string, func()) (cc.Entry, bool, error)
	}
	LocalVersion string
	LocalBytes   int64
}

var roles = []data.Role{data.Main, data.Background, data.Summary, data.Browser, data.Speech, data.Call, data.Synthesis, data.Image, data.Video}
var titles = map[data.Role]string{data.Main: "主聊", data.Background: "后台", data.Summary: "摘要", data.Browser: "浏览", data.Speech: "听写", data.Call: "通话", data.Synthesis: "播报", data.Image: "图片", data.Video: "视频"}

func policy(mode tooldata.Mode, title string) tooldata.Policy {
	return tooldata.Use(mode, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, title, tooldata.Generic, tooldata.NoActivity))
}

func (s Service) Register(r *a.Registration) {
	role := rttool.Field{Name: "role", Kind: "string", Schema: map[string]any{"type": "string", "enum": roles}}
	status := a.MakeEntry("setup.get_status", "tools/setup-get-status", policy(tooldata.Parallel, "查看配置状态"), []rttool.Field{role, {Name: "offset", Kind: "integer"}}, s.status)
	status.Guidance = s.guidance
	role.Required = true
	targets := rttool.Field{Name: "roles", Kind: "string_array", Required: true, Schema: map[string]any{"type": "array", "minItems": 1, "items": role.Schema}}
	set := a.MakeEntry("setup.set_model", "tools/setup-set-model", policy(tooldata.Change, "选择模型").WithBinding(tooldata.SetupBinding), []rttool.Field{targets, {Name: "revision", Kind: "integer", Required: true}, {Name: "provider", Kind: "string"}, {Name: "runtime", Kind: "string"}, {Name: "model", Kind: "string"}}, s.set)
	set.Approval = s.approval
	install := a.MakeEntry("setup.install", "tools/setup-install", policy(tooldata.Change, "安装程序或模型").WithBinding(tooldata.SetupBinding), []rttool.Field{{Name: "item", Kind: "string", Required: true}}, s.install)
	install.Approval = s.approval
	https := a.MakeEntry("setup.set_https", "tools/setup-set-https", policy(tooldata.Change, "设置本机 HTTPS").WithBinding(tooldata.SetupBinding), []rttool.Field{{Name: "enabled", Kind: "boolean", Required: true}}, s.setHTTPS)
	https.Approval = s.approval
	request := a.MakeEntry("setup.request_model", "tools/setup-request-model", policy(tooldata.Change, "请求配置模型"), []rttool.Field{role}, s.request)
	for _, e := range []a.Entry{status, set, install, https, request} {
		e.Allowed = w.Work.SetupText
		r.Entries.Set(e.Spec.Name, e)
	}
}

func (s Service) guidance(ctx context.Context, work w.Work) string {
	if !work.SetupText() {
		return ""
	}
	current := s.Models.SetupRoles()
	var missing []string
	for _, id := range roles {
		if v := current[id]; v != nil && !v.Available {
			missing = append(missing, titles[id])
		}
	}
	if len(missing) == 0 {
		return ""
	}
	return fmt.Sprintf(prompt.Resolve(ctx, "session/setup-missing"), strings.Join(missing, "、"))
}

func (s Service) OnboardingCapabilities(ctx context.Context) onboardingdata.Capabilities {
	caps := onboardingdata.Capabilities{Connectors: []string{}, Missing: []string{}}
	// The unfiltered status reads runtime readiness without fetching model lists.
	status, err := s.Models.SetupStatus(ctx, "", 0)
	if err != nil {
		return caps
	}
	for _, id := range roles {
		role := status.Roles[id]
		if role == nil || !role.Available {
			caps.Missing = append(caps.Missing, titles[id])
			continue
		}
		switch id {
		case data.Speech:
			caps.Speech = true
		case data.Call:
			caps.Call = true
		case data.Image:
			caps.Image = true
		case data.Synthesis:
			caps.Synthesis = true
		case data.Video:
			caps.Video = true
		}
	}
	if entries, err := s.Programs.List(ctx); err == nil {
		for _, entry := range entries {
			if entry.Available && entry.State == cc.Connected && !entry.NeedsReauth {
				caps.Connectors = append(caps.Connectors, entry.Name)
			}
		}
	}
	return caps
}

type statusResult struct {
	HTTPS setup.HTTPSStatus `json:"https"`
	models.SetupModels
	Programs []setup.Program `json:"programs"`
	Items    []setup.Item    `json:"items"`
}

func (s Service) localItem(local data.LocalSpeech) setup.Item {
	return setup.Item{ID: data.LocalProvider, Name: data.LocalModel, Version: s.LocalVersion, Source: "GitHub、ModelScope 或 Hugging Face", Supported: local.Supported, State: local.State, Reason: local.Reason, Bytes: s.LocalBytes, Downloaded: local.DownloadedBytes, RequiresSelection: local.Supported && !local.Selected && local.State != data.Ready}
}

func (s Service) items() ([]setup.Program, []setup.Item) {
	items := []setup.Item{s.localItem(s.Models.LocalSpeech())}
	if s.Browser != nil {
		items = append(items, s.Browser.BrowserItem())
	}
	programs := s.Programs.Programs()
	for _, p := range programs {
		if p.Install != nil {
			items = append(items, *p.Install)
		}
	}
	return programs, items
}
func (s Service) item(id string) (setup.Item, error) {
	_, items := s.items()
	for _, v := range items {
		if v.ID == id {
			return v, nil
		}
	}
	return setup.Item{}, rttool.InputError("请从 setup.get_status 的 items 中选择项目。")
}
func (s Service) status(ctx context.Context, _ a.Invocation, args rttool.Arguments) (any, error) {
	v, err := s.Models.SetupStatus(ctx, data.Role(args.Text("role")), int(args.Integer("offset")))
	if err != nil {
		return nil, rttool.InputError("无法查询，请核对岗位和分页位置。")
	}
	programs, items := s.items()
	result := statusResult{SetupModels: v, Programs: programs, Items: items}
	if s.HTTPS != nil {
		result.HTTPS = s.HTTPS.HTTPSStatus()
	}
	return result, nil
}

func (s Service) setHTTPS(ctx context.Context, _ a.Invocation, args rttool.Arguments) (any, error) {
	if s.HTTPS == nil {
		return nil, rttool.InputError("本机 HTTPS 暂不可用。")
	}
	result, err := s.HTTPS.SetHTTPS(ctx, args.Boolean("enabled"))
	if err != nil {
		return nil, rttool.InputError(err.Error())
	}
	return result, nil
}
func (s Service) request(ctx context.Context, i a.Invocation, args rttool.Arguments) (any, error) {
	id := args.Text("role")
	title := titles[data.Role(id)]
	if title == "" {
		return nil, rttool.InputError("岗位无效。")
	}
	if s.Models.SetupReady(ctx, id) {
		return map[string]any{"role": id, "available": true}, nil
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := s.Store.WaitForConnector(ctx, i.Work, chat.ModelWaitPrefix+id, title); err != nil {
		return nil, rttool.InputError("本轮无法发送配置卡片。")
	}
	return chat.WaitCard(chat.ModelWaitPrefix+id, title), nil
}
func (s Service) choice(ctx context.Context, args rttool.Arguments) (models.SetupPlan, string, string, error) {
	v := models.SetupChoice{Revision: args.Integer("revision"), Provider: args.Text("provider"), Runtime: args.Text("runtime"), Model: args.Text("model")}
	_ = json.Unmarshal(args["roles"], &v.Roles)
	plan, err := s.Models.SetupSelection(ctx, v)
	if err != nil {
		return models.SetupPlan{}, "", "", choiceError(err)
	}
	var names []string
	for _, role := range plan.Roles {
		names = append(names, titles[role])
	}
	target := plan.Model
	if target == "" {
		target = plan.Runtime + " 生图"
	}
	label := strings.Join(names, "、")
	title := label + "切换到 " + target
	summary := fmt.Sprintf("将%s岗位切换到 %s（来源 %s），保存后新任务生效。", label, target, plan.Provider+plan.Runtime)
	if plan.Provider == data.LocalProvider {
		item, _ := s.item(data.LocalProvider)
		summary += "首次选择将下载 " + download(item)
	}
	return plan, title, summary, nil
}

func choiceError(err error) error {
	if errors.Is(err, record.ErrConflict) {
		return rttool.InputError("配置已变化，请重新读取 setup.get_status。")
	}
	var source *models.SetupSourceError
	if errors.As(err, &source) {
		if len(source.Options) > 0 {
			return rttool.InputError("该模型有多个来源，请指定其中一个编号：" + strings.Join(source.Options, "、") + "。")
		}
		return rttool.InputError(titles[source.Role] + "岗位的可用来源中没有该模型，请核对来源和模型。")
	}
	return rttool.InputError("无法选择，请核对岗位、可用来源和候选模型。")
}

func (s Service) set(ctx context.Context, i a.Invocation, args rttool.Arguments) (any, error) {
	v, title, summary, err := s.choice(ctx, args)
	if err != nil {
		return nil, err
	}
	// A refreshed directory may have moved the only match to another source.
	if title != i.Authorization.CardTitle || summary != i.Authorization.Summary {
		return nil, choiceError(record.ErrConflict)
	}
	saved, err := s.Models.SetupSet(ctx, v)
	if err != nil {
		return nil, choiceError(err)
	}
	result := map[string]any{"revision": saved.Revision, "applied": true, "before": saved.Before, "after": saved.After, "changed": saved.Changed}
	if v.Provider == data.LocalProvider {
		item := s.localItem(s.Models.LocalSpeech())
		result["item"] = item
		if preparing(item) {
			result["auto_resume"], result["message"] = s.waitForInstall(ctx, i.Work, item)
		}
	}
	return result, nil
}

type installation struct {
	setup.Item
	AutoResume bool   `json:"auto_resume"`
	Message    string `json:"message,omitempty"`
}

func (s Service) install(ctx context.Context, i a.Invocation, args rttool.Arguments) (any, error) {
	id := args.Text("item")
	item, err := s.item(id)
	if err != nil {
		return nil, err
	}
	if !item.Supported || item.State == "installed" || item.State == data.Ready || item.RequiresSelection {
		return installation{Item: item}, nil
	}
	switch {
	case preparing(item):
		// Join the existing attempt without starting another download.
	case id == "browser":
		item = s.Browser.InstallBrowser(ctx)
	case id == data.LocalProvider:
		status := s.Models.LocalSpeech()
		if status.Selected && status.State == data.Failed {
			status, err = s.Models.ChangeLocalSpeech(ctx, status.Revision, data.LocalChange{Retry: true})
		}
		item = s.localItem(status)
	default:
		var active bool
		_, active, err = s.Programs.Install(ctx, strings.TrimPrefix(id, "connector:"), nil)
		if active {
			// The worker may already have finished by the next status read.
			item.State, item.Reason = "installing", ""
		} else if err == nil {
			item, err = s.item(id)
		}
	}
	if err != nil {
		return nil, rttool.InputError("未能启动安装，请查看 setup.get_status。")
	}
	result := installation{Item: item}
	if preparing(item) {
		result.AutoResume, result.Message = s.waitForInstall(ctx, i.Work, item)
	}
	return result, nil
}

func preparing(item setup.Item) bool {
	if !item.Supported || item.RequiresSelection {
		return false
	}
	switch item.State {
	case "installing", data.Downloading, data.Verifying, data.Preparing:
		return true
	}
	return false
}

func (s Service) waitForInstall(ctx context.Context, work w.Work, item setup.Item) (bool, string) {
	message := "安装进行中。"
	if item.ID == data.LocalProvider {
		message = "已开始下载，就绪后自动启用。"
	}
	if err := s.Store.WaitForConnector(ctx, work, setup.InstallWaitPrefix+item.ID, ""); err != nil {
		return false, message + "未能登记自动续接，请用 setup.get_status 核实结果。"
	}
	return true, message + "30 分钟内完成或失败后将自动续接。"
}

// ResumeInstalls reads only local installation state, outside the write lock.
// A missing attempt after a restart must not be reported as a successful install.
func (s Service) ResumeInstalls(ctx context.Context) error {
	waits, err := s.Store.PendingInstalls(ctx)
	if err != nil || len(waits) == 0 {
		return err
	}
	var items []setup.Item
	for _, wait := range waits {
		if wait.Result.Item == "" {
			if items == nil {
				_, items = s.items()
			}
			result := setup.InstallResult{Item: wait.ItemID, State: data.Failed, Reason: "安装项目已不可用。"}
			for _, item := range items {
				if item.ID == wait.ItemID {
					result = installOutcome(item)
					break
				}
			}
			if result.Item == "" {
				continue
			}
			wait.Result = result
		}
		if err := s.Store.ResumeInstallChat(ctx, wait); err != nil {
			return err
		}
	}
	return nil
}

func installOutcome(item setup.Item) setup.InstallResult {
	result := setup.InstallResult{Item: item.ID, State: item.State}
	switch {
	case preparing(item):
		return setup.InstallResult{}
	case item.RequiresSelection:
		result.State, result.Reason = data.Failed, "本机听写已取消选择。"
	case item.State == "installed" || item.State == data.Ready:
	case item.Reason != "":
		result.State, result.Reason = data.Failed, item.Reason
	default:
		result.State, result.Reason = data.Failed, "安装未完成，当前没有正在运行的安装任务。"
	}
	return result
}

func download(item setup.Item) string {
	return fmt.Sprintf("%s（%s），来源：%s，下载约 %s。", item.Name, item.Version, item.Source, size(item.Bytes))
}
func (s Service) approval(ctx context.Context, work w.Work, c rttool.Call, args rttool.Arguments) (p.Action, error) {
	var title, summary string
	if c.Name == "setup.set_https" {
		title, summary = "关闭本机 HTTPS", "保存设置，停止接受新的 HTTPS 连接，保留本机证书。"
		if args.Boolean("enabled") {
			title, summary = "开启本机 HTTPS", "保存设置，在当前端口启用 HTTPS。首次使用需在设备上信任本机证书。"
		}
	} else if c.Name == "setup.set_model" {
		var err error
		_, title, summary, err = s.choice(ctx, args)
		if err != nil {
			return p.Action{}, err
		}
	} else {
		item, err := s.item(args.Text("item"))
		if err != nil {
			return p.Action{}, err
		}
		title = "安装 " + item.Name
		summary = "仅在本机安装 " + download(item)
		if item.ID == "browser" && item.Bytes == 0 && item.Supported {
			title = "启用本机浏览器"
			summary = "检查并启用本机已有的 Chrome 或 Chromium，不需要下载。"
		}
	}
	action := p.Action{Name: c.Name, Category: p.Instance, Origin: "local", ScopeID: c.Name, Sensitive: true, CardTitle: title, Summary: summary, Operation: summary}
	action.Digest = action.InstanceDigest(work.SessionID, work.ID, fmt.Sprintf("%d:%s", c.Step, c.ID), c.Arguments)
	return action, nil
}

func size(bytes int64) string {
	const mb = 1_000_000
	if bytes >= 1000*mb {
		return fmt.Sprintf("%.1f GB", float64(bytes)/(1000*mb))
	}
	return fmt.Sprintf("%d MB", max(1, (bytes+mb/2)/mb))
}
