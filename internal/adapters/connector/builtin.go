package connector

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/auth"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	"github.com/dearsprout/sprout/internal/adapters/connector/mail"
	"github.com/dearsprout/sprout/internal/adapters/connector/services"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type builtins struct {
	store     cc.DeviceStore
	hub       *deviceHub
	providers map[string]*provider
}
type localMethod struct{ key, label, mode, commands string }
type localDefinition struct {
	id, name, description, aliases string
	methods                        []localMethod
}

// SetMailFiles is called at assembly time before the catalog is published.
func (c *Catalog) SetMailFiles(files mail.Files) { c.provider("mail").mail.Files = files }

func (c *Catalog) IsBuiltin(id string) bool {
	r, err := c.find(id)
	return err == nil && r.binding != nil && r.binding.local != nil
}

func (c *Catalog) WithBuiltins(store cc.DeviceStore, home string, transport http.RoundTripper, screen func(context.Context, string, map[string]string) error, dial mail.Dial) (*Catalog, error) {
	local := &builtins{store: store, hub: newDeviceHub(), providers: map[string]*provider{}}
	client := &http.Client{Timeout: 20 * time.Second, Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	entries := slices.Clone(c.entries)
	for _, d := range []localDefinition{
		{"apple_calendar", "日历", "查看和安排 iPhone 上的日程。", "手机日历 苹果日历 行程 calendar", []localMethod{
			{"calendar.read", "查看日程", "allow", "list_events"}, {"calendar.create", "新建日程", "allow", "create_event"}, {"calendar.manage", "修改或删除日程", "ask", "update_event delete_event"}}},
		{"apple_reminders", "提醒事项", "查看、新建和完成 iPhone 上的提醒事项。", "手机提醒事项 待办 清单 reminders", []localMethod{
			{"reminders.read", "查看提醒事项", "allow", "list"}, {"reminders.write", "新建或完成提醒事项", "allow", "create complete"}, {"reminders.manage", "修改或删除提醒事项", "ask", "update delete"}}},
		{"apple_maps", "地图", "查找地点、规划路线，或在你允许后获取当前位置。", "系统地图 苹果地图 附近 路线 导航 maps", []localMethod{
			{"maps.read", "查找地点、路线和当前位置", "allow", "search directions current_location"}}},
		{"zhihu", "知乎", "搜索知乎，查看热榜、回答、收藏和关注。", "知乎热榜 收藏夹 zhihu", []localMethod{
			{"zhihu.read", "查看知乎内容、收藏和关注", "allow", "search hot_list question_answers collections favlists favlist_contents followees"}}},
		{"weread", "微信读书", "查书、看书架和阅读进度，回顾划线和读书笔记，发现好书。", "书架 划线 读书笔记 微信阅读 书评 读书时长 书籍 阅读统计 想法 推荐书", []localMethod{
			{"weread.read", "查看书籍、阅读记录、笔记和推荐", "allow", "search book chapters shelf progress reading_detail stats notebooks highlights thoughts popular_highlights reviews recommend similar friends"}}},
		{"netease_music", "网易云音乐", "搜索音乐，查看日推和听歌记录，收藏歌曲或整理歌单。", "网易云 歌单 听歌 日推 每日推荐 歌词 歌手 专辑 红心歌曲 音乐", []localMethod{
			{"music.read", "搜索歌曲、歌手、专辑、歌单，查看推荐和收藏", "allow", "search daily liked playlists playlist recent lyrics"},
			{"music.write", "收藏歌曲、新建歌单或加歌", "allow", "like create_playlist add_song"},
			{"music.manage", "取消收藏、移除歌曲或删除歌单", "ask", "unlike remove_song delete_playlist"}}},
		{"mail", "邮箱", "查看收件箱和其他文件夹，搜索、收发和整理邮件，管理草稿和附件。", "邮件 收件箱 电子邮件 发信 未读 附件 QQ邮箱 163 126 iCloud Gmail email", []localMethod{
			{"mail.read", "查看文件夹、搜索和阅读邮件、下载附件", "allow", "folders list search read download_attachment"},
			{"mail.send", "发送、回复或转发邮件", "ask", "send reply reply_all forward send_draft"},
			{"mail.manage", "管理草稿、标记、移动和复制邮件", "ask", "create_draft update_draft delete_draft mark_read mark_unread star unstar move copy archive trash"}}},
		{"kuaidi100", "快递100", "用单号查快递物流、识别快递公司，预估运费和到达时间。", "快递 物流 单号 运费 顺丰 中通 包裹 快递查询", []localMethod{
			{"kuaidi100.read", "查询快递、预估时效和运费（可能收费）", "allow", "query_trace auto_number estimate_time estimate_time_with_logistic estimate_price"}}},
		{"ctrip", "携程", "通过携程问道查机票、酒店、火车票（含高铁）、门票和行程方案。", "携程问道 机票 航班 酒店 火车票 高铁 门票 旅行 旅游 行程", []localMethod{
			{"ctrip.read", "查询酒店、交通、门票和行程建议", "allow", "query"}}},
	} {
		def := cc.Definition{ID: d.id, Name: d.name, Description: d.description, ManagementKind: cc.Auth, Category: &cc.Category{ID: "life", Title: "生活"}}
		if !strings.HasPrefix(d.id, "apple_") {
			account := &auth.Account{File: auth.File(filepath.Join(home, "private", d.id+".json"))}
			p := &provider{id: d.id, Account: account, service: services.Client{Account: account, ID: d.id, HTTP: client, Screen: screen}}
			if d.id == "mail" {
				p.mail = mail.Client{Account: account, Transport: mail.Network{Dial: dial}}
			}
			if d.id == "netease_music" {
				p.service.Music = services.MusicCLI{Dir: filepath.Join(home, "tools", "ncm-cli"), Client: client, Screen: screen}
			}
			local.providers[d.id] = p
		}
		switch d.id {
		case "mail":
			def.Category = &cc.Category{ID: "productivity", Title: "效率"}
		case "weread", "netease_music":
			def.Category = &cc.Category{ID: "media", Title: "阅读与音乐"}
		case "ctrip":
			def.Category = &cc.Category{ID: "travel", Title: "出行"}
		case "zhihu":
			def.Category = &cc.Category{ID: "news", Title: "资讯"}
		}
		pkg := Package{Aliases: strings.Fields(d.aliases), Methods: map[string]ManifestMethod{}, Commands: map[string]string{}}
		for _, m := range d.methods {
			method := cc.Method{ID: m.key, Name: m.label, BackgroundRead: strings.HasSuffix(m.key, ".read") && d.id != "kuaidi100"}
			def.Methods = append(def.Methods, method)
			pkg.Methods[m.key] = ManifestMethod{Method: method, Permission: m.mode}
			for _, cmd := range strings.Fields(m.commands) {
				pkg.Commands[cmd] = m.key
			}
		}
		pkg.Definition = def
		binding := &packageBinding{pkg: pkg, local: local}
		entries = append(entries, Registration{Definition: def, Status: binding.localStatus, binding: binding,
			device: binding.connection(Status{}).Type == "device"})
	}
	result, err := New(entries...)
	if err == nil {
		result.local = local
	}
	return result, err
}

func (b *packageBinding) capability() string {
	return strings.TrimPrefix(b.pkg.Definition.ID, "apple_")
}
func (b *packageBinding) connection(s Status) cc.Connection {
	if b.cli != nil {
		return b.cli.Connection()
	}
	if p := b.local.providers[b.pkg.Definition.ID]; p != nil {
		return p.connection(s.credentialRevision != "")
	}
	return cc.Connection{Type: "device", Capability: b.capability()}
}
func (b *packageBinding) localStatus(ctx context.Context) (Status, error) {
	if p := b.local.providers[b.pkg.Definition.ID]; p != nil {
		return p.status()
	}
	cap := b.capability()
	rows, err := b.local.store.DeviceCapabilities(ctx, "", cap)
	status := Status{Available: true}
	for _, v := range rows {
		if v.Available() {
			status.RemoteConnected = true
			if status.lastSyncedAt == nil {
				status.lastSyncedAt = v.SyncedAt
			}
		}
	}
	return status, err
}
func (b *packageBinding) disconnect(ctx context.Context) error {
	if b.cli != nil {
		return b.cli.Disconnect(ctx)
	}
	if p := b.local.providers[b.pkg.Definition.ID]; p != nil {
		return p.disconnect()
	}
	cap := b.capability()
	h := b.local.hub
	h.mu.Lock()
	defer h.mu.Unlock()
	if err := b.local.store.DisconnectDevices(ctx, cap); err != nil {
		return err
	}
	h.revokeLocked("", cap)
	return nil
}

const (
	readPermissionLabel  = "读取权限"
	writePermissionLabel = "写入权限"
)

func (b *packageBinding) localPermissions(ctx context.Context, revision string, change *cc.MethodPermissionChange) (cc.MethodPermissionSnapshot, error) {
	id := b.pkg.Definition.ID
	old, modes, err := b.local.store.LocalPermissions(ctx, id)
	if err != nil {
		return cc.MethodPermissionSnapshot{}, err
	}
	rev := old
	if rev == "" {
		rev = fmt.Sprintf("%x", sha256.Sum256([]byte(id)))
	}
	if revision != "" {
		if rev != revision {
			return cc.MethodPermissionSnapshot{}, cc.ErrPermissionConflict
		}
		if change == nil {
			clear(modes)
		} else {
			if _, ok := b.pkg.Methods[change.MethodID]; !ok {
				return cc.MethodPermissionSnapshot{}, cc.ErrNotFound
			}
			modes[change.MethodID] = change.Mode
		}
		digest := sha256.Sum256([]byte(auth.NewID()))
		rev = hex.EncodeToString(digest[:])
		if err := b.local.store.SaveLocalPermissions(ctx, id, old, rev, modes); err != nil {
			return cc.MethodPermissionSnapshot{}, err
		}
	}
	groups := make(map[string][]cc.MethodPermission, 2)
	for _, m := range b.pkg.Definition.Methods {
		mode, source := b.pkg.Methods[m.ID].Permission, "default"
		if override, ok := modes[m.ID]; ok {
			if !manifest.ValidPermission(override) {
				return cc.MethodPermissionSnapshot{}, cc.ErrPermissionDenied
			}
			mode, source = override, "user_override"
		}
		label := writePermissionLabel
		if strings.HasSuffix(m.ID, ".read") {
			label = readPermissionLabel
		}
		groups[label] = append(groups[label], cc.MethodPermission{Key: m.ID, Label: m.Name, Mode: mode, ModeOptions: []string{"allow", "ask", "deny"}, ModeSource: source})
	}
	snapshot := cc.MethodPermissionSnapshot{Revision: rev, Sections: []cc.MethodPermissionSection{}}
	for _, label := range []string{readPermissionLabel, writePermissionLabel} {
		if methods := groups[label]; len(methods) > 0 {
			snapshot.Sections = append(snapshot.Sections, cc.MethodPermissionSection{
				Label: label, Groups: []cc.MethodPermissionGroup{{Methods: methods}},
			})
		}
	}
	return snapshot, nil
}
