package assistant

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/adapters/connector"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	p "github.com/dearsprout/sprout/internal/security/review/permission"
)

type connectorChatStore struct{ workStore }

func (*connectorChatStore) PermissionPolicy(context.Context) (p.Snapshot, error) {
	return p.Snapshot{Revision: 1, Defaults: p.Defaults{Level: p.LevelAuto}}, nil
}

func (*connectorChatStore) WaitForConnector(context.Context, workdata.Work, string, string) error {
	return errors.New("unexpected connection request")
}

type chatDevices struct {
	cc.DeviceStore
	reads int
}

func (*chatDevices) HasIOSInstallation(context.Context) (bool, error) { return true, nil }

func (s *chatDevices) DeviceCapabilities(_ context.Context, _, capability string) ([]cc.DeviceCapability, error) {
	switch capability {
	case "calendar":
		s.reads++
		return []cc.DeviceCapability{{Capability: capability, Enabled: s.reads == 2, Authorization: "authorized", Installation: "private-installation"}}, nil
	case "maps":
		return nil, errors.New("private-status-failure")
	}
	return nil, nil
}

func TestCurrentConnectorsInModelRequests(t *testing.T) {
	for _, kind := range []string{"chat", "subagent"} {
		t.Run(kind, func(t *testing.T) {
			store := &connectorChatStore{}
			c, err := connector.New(connector.Registration{
				Definition: cc.Definition{ID: "external_package", Name: "private-package", ManagementKind: cc.Auth},
				Status: func(context.Context) (connector.Status, error) {
					t.Fatal("unbound package was probed")
					return connector.Status{}, nil
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			c, err = c.WithBuiltins(&chatDevices{}, t.TempDir(), nil, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			registry := toolspkg.New(store, nil, nil, nil, nil, c)
			w := traceWork(kind)
			m := replies(llm.Assistant("done"))
			if kind == "chat" {
				m = replies(
					llm.Assistant("", llm.ToolCall{ID: "search", Name: "connector.search", Arguments: `{"query":"热榜"}`}),
					llm.Assistant("", llm.ToolCall{ID: "commands", Name: "connector.list_commands", Arguments: `{"connector_id":"zhihu"}`}),
					llm.Assistant("done"))
			}
			r := fixtureRuntime(store, m, nil, nil, registry, testAuthorizer(store))
			traceExecute(t, r, w, m, len(m.Replies))
			want := 9
			if kind == "subagent" {
				want = 8
			}
			for i, q := range m.Requests {
				tail := q.Messages[len(q.Messages)-1]
				text := tail.Text()
				status := []string{"未连接", "已连接", "未连接"}[i]
				if !slices.Contains(q.CacheBreakpoints, len(q.Messages)-2) || strings.Contains(q.System, "### 当前连接器") || strings.Count(text, "connector_id=") != want ||
					!strings.Contains(text, "apple_calendar，"+status) || !strings.Contains(text, "apple_maps，状态未知") ||
					!strings.Contains(text, "zhihu，未连接") || strings.Contains(text, "private-") || strings.Contains(text, "external_package") {
					t.Fatalf("unexpected dynamic guidance: %s", text)
				}
				if kind == "subagent" && (!strings.Contains(text, "只读") || strings.Contains(text, "新建") || strings.Contains(text, "安排")) {
					t.Fatal(text)
				}
				if i == 0 {
					t.Log(text)
				}
			}
			initial := m.Requests[0].Tools
			for _, name := range []string{"connector.search", "connector.list_commands", "connector.invoke", "connector.connect", "connector.list_accounts"} {
				visible := slices.ContainsFunc(initial, func(spec llm.Tool) bool { return spec.Name == name })
				if visible != (kind == "chat" && name != "connector.list_accounts") {
					t.Errorf("%s initial visibility = %v", name, visible)
				}
			}
			if kind == "chat" && (!strings.Contains(m.Requests[1].Messages[len(m.Requests[1].Messages)-2].Text(), "知乎") ||
				!strings.Contains(m.Requests[2].Messages[len(m.Requests[2].Messages)-2].Text(), "hot_list")) {
				t.Fatal("direct connector calls did not reach the catalog")
			}
		})
	}
}
