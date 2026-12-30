package tools

import (
	"context"

	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
	assistant "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type connectorWaitStore interface {
	WaitForConnector(context.Context, workdata.Work, string, string) error
}

func (r *Tools) registerConnect(catalog Connectors) {
	store, ok := r.Store.(connectorWaitStore)
	if !ok {
		return
	}
	const name = "connector.connect"
	r.Add(name, "tools/connector-connect", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Connect, "连接", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("connector_id")}, func(ctx context.Context, w assistant.Invocation, args rttool.Arguments) (any, error) {
		id := args.Text("connector_id")
		e, err := catalog.Get(ctx, id)
		if err != nil {
			return nil, err
		}
		if !catalog.IsBuiltin(id) {
			return nil, rttool.InputError("此连接器请使用原有的连接方式。")
		}
		if !e.Available {
			return nil, cc.ErrUnavailable
		}
		if e.State == cc.Connected && !e.NeedsReauth {
			return nil, rttool.InputError("已连接，请直接调用连接器。")
		}
		if err := store.WaitForConnector(ctx, w.Work, id, e.Name); err != nil {
			return nil, err
		}
		return map[string]string{"card": "connector_connect", "id": id}, nil
	})
	entry := r.Entries.Get(name)
	entry.Allowed = func(w workdata.Work) bool { return w.InteractiveChat() }
	r.Entries.Set(name, entry)
}
