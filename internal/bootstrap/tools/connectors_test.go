package tools

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	connectorsdata "github.com/dearsprout/sprout/internal/features/connectors/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type connectorDevices struct{ connectorcontract.DeviceStore }

func (connectorDevices) HasIOSInstallation(context.Context) (bool, error) { return true, nil }

func (connectorDevices) DeviceCapabilities(context.Context, string, string) ([]connectorcontract.DeviceCapability, error) {
	return nil, nil
}

func TestBuiltinConnectorDiscoveryAndAccounts(t *testing.T) {
	ctx := t.Context()
	catalog, _ := connector.New()
	catalog, err := catalog.WithBuiltins(connectorDevices{}, t.TempDir(), nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	r := New(&cliCard{}, nil, nil, nil, nil, catalog)
	w := workdata.Work{Submission: workdata.Submission{Kind: "chat"}}
	guide := r.Entries.Get(connectorsdata.InvokeConnector).Guidance
	text := guide(ctx, w)
	if strings.Count(text, "connector_id=") != 9 {
		t.Fatal(text)
	}
	t.Log(text)
	for id, queries := range map[string][]string{
		"apple_calendar":  {"日程", "日历", "行程"},
		"apple_reminders": {"待办", "提醒事项"},
		"apple_maps":      {"地图", "路线", "附近"},
		"weread":          {"书架", "划线", "读书笔记"},
		"netease_music":   {"歌单", "日推", "听歌"},
		"mail":            {"邮件", "收件箱"},
		"kuaidi100":       {"快递", "物流", "单号"},
		"ctrip":           {"酒店", "机票", "火车票", "高铁"},
		"zhihu":           {"知乎", "热榜", "收藏", "关注"},
	} {
		gotCommands := r.Execute(ctx, w, rttool.Call{ToolCall: llm.ToolCall{Name: "connector.list_commands", Arguments: fmt.Sprintf(`{"connector_id":%q}`, id)}})
		var commands []connectorcontract.Command
		if json.Unmarshal([]byte(gotCommands), &commands) != nil || len(commands) == 0 {
			t.Fatal("no command guide", id, gotCommands)
		}
		for _, cmd := range commands {
			if cmd.ArgumentsHelp == "" {
				t.Error("missing command guide", id, cmd.Name)
			}
		}
		for _, query := range queries {
			got := r.Execute(ctx, w, rttool.Call{ToolCall: llm.ToolCall{Name: "connector.search", Arguments: fmt.Sprintf(`{"query":%q}`, query)}})
			var rows []struct{ ID, Name, Description, Status string }
			if err := json.Unmarshal([]byte(got), &rows); err != nil || !slices.ContainsFunc(rows, func(row struct{ ID, Name, Description, Status string }) bool {
				return row.ID == id && row.Name != "" && row.Description != "" && row.Status == "未连接"
			}) {
				t.Errorf("%s: %s", query, got)
			}
		}
		got := r.Execute(ctx, w, rttool.Call{ToolCall: llm.ToolCall{Name: "connector.list_accounts", Arguments: fmt.Sprintf(`{"connector_id":%q}`, id)}})
		if !strings.Contains(got, `"supportsMultipleAccounts":false`) || !strings.Contains(got, `"account_id_required":false`) || !strings.Contains(got, "未连接") {
			t.Error(id, got)
		}
	}
	if got := r.Execute(ctx, w, rttool.Call{ToolCall: llm.ToolCall{Name: "connector.list_accounts", Arguments: `{"connector_id":"missing"}`}}); !strings.Contains(got, connectorcontract.ErrNotFound.Error()) {
		t.Fatal(got)
	}
	w.Kind = "subagent"
	if text := guide(ctx, w); strings.Contains(text, "kuaidi100") || strings.Count(text, "connector_id=") != 8 {
		t.Fatal(text)
	}
	for _, tc := range []struct{ tool, args string }{
		{"connector.search", `{"query":"快递"}`},
		{"connector.list_commands", `{"connector_id":"kuaidi100"}`},
	} {
		if got := r.Execute(ctx, w, rttool.Call{ToolCall: llm.ToolCall{Name: tc.tool, Arguments: tc.args}}); got != "[]" {
			t.Errorf("paid command visible in background: %s", got)
		}
	}
	for _, spec := range r.Specs(ctx, w) {
		if spec.Name == "connector.connect" || spec.Name == "connector.list_accounts" {
			t.Fatal(spec.Name)
		}
	}
}
