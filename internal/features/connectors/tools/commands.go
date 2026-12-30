package tools

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"time"

	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	connectorsdata "github.com/dearsprout/sprout/internal/features/connectors/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

var connectorInvokeFields = []rttool.Field{
	rttool.Required("connector_id"), rttool.Optional("command"), {Name: "argv", Kind: "string_array"}, rttool.Optional("account_id"), {Name: "arguments", Kind: "object"},
}

// Method defaults come from the connector. Only the host decides whether a
// foreground invocation uses those defaults instead of a user's ask/deny.
func (r *Tools) connectorPolicy(ctx context.Context, foreground bool) (permissions.Snapshot, error) {
	if !foreground {
		return permissions.Snapshot{}, nil
	}
	store, ok := r.Store.(interface {
		PermissionPolicy(context.Context) (permissions.Snapshot, error)
	})
	if !ok {
		return permissions.Snapshot{}, connectorcontract.ErrUnavailable
	}
	return store.PermissionPolicy(ctx)
}

func (r *Tools) RegisterConnectorCalls(catalog Connectors) {
	if catalog == nil || !catalog.Callable() {
		return
	}
	r.registerConnect(catalog)
	r.Add("connector.list_commands", "tools/connector-list-commands", tooldata.Use(tooldata.Serial, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Commands, "可用操作", tooldata.Generic, tooldata.NoActivity)).ForConnectorLookup(),
		[]rttool.Field{rttool.Required("connector_id")}, func(ctx context.Context, call assistantdata.Invocation, args rttool.Arguments) (any, error) {
			id := args.Text("connector_id")
			readOnly := call.Kind == workdata.KindSubagent || call.BoundConnectorReads()
			if readOnly && !catalog.IsBuiltin(id) {
				return nil, connectorcontract.ErrPermissionDenied
			}
			policy, err := r.connectorPolicy(ctx, call.InteractiveChat())
			if err != nil {
				return nil, err
			}
			manual, commands, err := catalog.CLICommands(ctx, id, policy.Defaults.Level.IgnoresOverrides())
			if err != nil {
				return nil, err
			}
			if manual == "" {
				commands, err = catalog.Commands(ctx, id)
			}
			if readOnly {
				commands = slices.DeleteFunc(commands, func(c connectorcontract.Command) bool { return !c.BackgroundRead })
			}
			if manual != "" {
				return map[string]any{"instructions": manual, "commands": commands}, nil
			}
			if err != nil || len(commands) == 0 || commands[0].ArgumentsPrompt == "" {
				return commands, err
			}
			help := map[string]string{}
			for _, line := range strings.Split(promptdata.Resolve(ctx, commands[0].ArgumentsPrompt), "\n") {
				name, args, _ := strings.Cut(line, " ")
				help[name] = args
			}
			for i := range commands {
				commands[i].ArgumentsHelp = help[commands[i].Name]
			}
			return commands, nil
		})
	r.Add("connector.list_accounts", "tools/connector-list-accounts", tooldata.Use(tooldata.Serial, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Accounts, "账号", tooldata.Generic, tooldata.NoActivity)),
		[]rttool.Field{rttool.Required("connector_id")}, func(ctx context.Context, _ assistantdata.Invocation, args rttool.Arguments) (any, error) {
			id := args.Text("connector_id")
			if catalog.IsBuiltin(id) {
				e, err := catalog.Get(ctx, id)
				if err != nil {
					return nil, err
				}

				return map[string]any{"id": id, "status": connectionStatus(e, nil), "supportsMultipleAccounts": false, "account_id_required": false}, nil
			}
			return catalog.Accounts(ctx, id)
		})
	r.Add(connectorsdata.InvokeConnector, "tools/connector-invoke", tooldata.Use(tooldata.Change, tooldata.Shared, tooldata.Interactive, 2*time.Minute, tooldata.Show(tooldata.Invoke, "查看", tooldata.Generic, tooldata.NoActivity)).WithBinding(tooldata.ConnectorBinding),
		connectorInvokeFields,
		func(ctx context.Context, call assistantdata.Invocation, args rttool.Arguments) (any, error) {
			id := args.Text("connector_id")
			input, err := connectorInvocation(catalog, call.Work, args)
			if err != nil {
				return nil, err
			}
			if input.Foreground {
				policy, err := r.connectorPolicy(ctx, true)
				if err != nil || policy.Revision != call.Authorization.CheckedRevision {
					return nil, connectorcontract.ErrPermissionDenied
				}
				input.IgnoreOverrides = policy.Defaults.Level.IgnoresOverrides()
				input.CheckPolicy = func(ctx context.Context) error {
					current, err := r.connectorPolicy(ctx, true)
					if err != nil || current.Revision != policy.Revision {
						return connectorcontract.ErrPermissionDenied
					}
					return nil
				}
			}
			return catalog.InvokeApproved(ctx, id, input, call.Authorization.Digest)
		})
	entry := r.Entries.Get(connectorsdata.InvokeConnector)
	entry.Guidance = connectorGuidance(catalog)
	entry.Validate = validateInvocation
	entry.Allowed = func(w workdata.Work) bool { return w.KindPolicy().Conversational || w.BoundConnectorReads() }
	entry.Approval = func(ctx context.Context, work workdata.Work, call rttool.Call, args rttool.Arguments) (permissions.Action, error) {
		id := args.Text("connector_id")
		action := permissions.Action{Category: permissions.Connectors, Name: call.Name, Origin: id}
		input, err := connectorInvocation(catalog, work, args)
		if err != nil {
			return action, err
		}
		policy, err := r.connectorPolicy(ctx, input.Foreground)
		if err != nil {
			return action, err
		}
		action.CheckedRevision = policy.Revision
		input.IgnoreOverrides = policy.Defaults.Level.IgnoresOverrides()
		plan, err := catalog.PrepareInvocation(ctx, id, input)
		if err != nil {
			return action, err
		}
		if (work.Kind != workdata.KindChat || work.Scheduled) && !plan.BackgroundRead {
			return action, connectorcontract.ErrPermissionDenied
		}
		action.BackgroundConnectorRead = plan.BackgroundRead
		describeInvocation(&action, plan, input)
		action.Sensitive = action.ScreenOnly || action.ExternalWrite
		action.Summary, action.Digest, action.ConnectorMode = plan.Summary, plan.Digest, plan.Mode
		action.ScopeID = permissions.SiteID(id + "\x00" + plan.Method + "\x00" + plan.Account)
		return action, nil
	}
	r.Entries.Set(connectorsdata.InvokeConnector, entry)
}

func connectorInvocation(catalog Connectors, work workdata.Work, args rttool.Arguments) (connectorcontract.Invocation, error) {
	if (work.Kind != workdata.KindChat || work.Scheduled) && !catalog.IsBuiltin(args.Text("connector_id")) {
		return connectorcontract.Invocation{}, connectorcontract.ErrPermissionDenied
	}
	input := connectorcontract.Invocation{
		Foreground: work.InteractiveChat(), InstallationID: work.InstallationID,
		Command: args.Text("command"), AccountID: args.Text("account_id"), Arguments: args["arguments"],
	}
	if args.Has("argv") {
		if err := json.Unmarshal(args["argv"], &input.Argv); err != nil {
			return connectorcontract.Invocation{}, connectorcontract.ErrInvalidInvocation
		}
	}
	return input, nil
}

func validateInvocation(fields []rttool.Field, call rttool.Call) (rttool.Arguments, error) {
	a, err := rttool.ParseArguments(fields, call.Arguments)
	if err != nil {
		return nil, err
	}
	if a.Has("argv") {
		var words []*string
		if a.Has("command") || a.Has("arguments") || a.Has("account_id") || json.Unmarshal(a["argv"], &words) != nil || len(words) == 0 || slices.Contains(words, nil) {
			return nil, rttool.InputError("CLI 只传 connector_id 和非空字符串数组 argv")
		}
	} else if strings.TrimSpace(a.Text("command")) == "" {
		return nil, rttool.InputError("missing command or argv")
	}
	return a, nil
}
