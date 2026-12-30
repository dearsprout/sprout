package tools

import (
	"context"
	"fmt"
	"strings"
	"time"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type connectorMatch struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Status      string `json:"status"`
}

func connectionStatus(e cc.Entry, err error) string {
	switch {
	case err != nil:
		return "状态未知"
	case e.NeedsReauth:
		return "需重新连接"
	case !e.Available:
		return "状态未知"
	case e.State == cc.Connected:
		return "已连接"
	case e.State == cc.Disconnected:
		return "未连接"
	default:
		return "状态未知"
	}
}

func matches(ctx context.Context, catalog Connectors, query string, localOnly, readOnly bool) []connectorMatch {
	out := []connectorMatch{}
	for _, d := range catalog.Search(ctx, query, localOnly) {
		if readOnly {
			if !catalog.IsBuiltin(d.ID) {
				continue
			}
			d.Description = ""
			for _, m := range d.Methods {
				if m.BackgroundRead {
					d.Description = m.Name
					break
				}
			}
			if d.Description == "" {
				continue
			}
		}
		// Keep a slow upstream probe from blocking the turn or unrelated entries.
		probe, cancel := context.WithTimeout(ctx, 2*time.Second)
		e, err := d.Read(probe)
		cancel()
		out = append(out, connectorMatch{ID: d.ID, Name: d.Name, Description: d.Description, Status: connectionStatus(e, err)})
	}
	return out
}

func connectorGuidance(catalog Connectors) func(context.Context, workdata.Work) string {
	return func(ctx context.Context, w workdata.Work) string {
		readOnly := w.Kind == workdata.KindSubagent
		if !w.InteractiveChat() && !readOnly {
			return ""
		}
		var lines []string
		for _, m := range matches(ctx, catalog, "", true, readOnly) {
			lines = append(lines, fmt.Sprintf("- %s（connector_id=%s，%s）%s", m.Name, m.ID, m.Status, m.Description))
		}
		if len(lines) == 0 {
			return ""
		}
		id := "session/connectors"
		if readOnly {
			id = "session/connectors-read-only"
		}
		return fmt.Sprintf(promptdata.Resolve(ctx, id), strings.Join(lines, "\n"))
	}
}

func (r *Tools) RegisterConnectors(catalog Connectors) {
	if catalog == nil {
		return
	}
	r.Add("connector.search", "tools/connector-search", tooldata.Use(tooldata.Serial, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Search, "搜索连接器", tooldata.Generic, tooldata.NoActivity)).ForConnectorLookup(), []rttool.Field{rttool.Required("query")}, func(ctx context.Context, call assistantdata.Invocation, a rttool.Arguments) (any, error) {
		return matches(ctx, catalog, a.Text("query"), false, call.Kind == workdata.KindSubagent || call.BoundConnectorReads()), nil
	})
}
