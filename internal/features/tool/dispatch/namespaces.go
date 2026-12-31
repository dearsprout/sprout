package dispatch

import (
	"context"
	"encoding/json"
	"sort"

	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	"github.com/dearsprout/sprout/internal/features/tool/discovery"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

func (r *Dispatcher) RegisterNamespaces() {
	entry := assistantdata.MakeEntry(discovery.LoadToolNamespace, "tools/tool-load", tooldata.Use(tooldata.Serial, tooldata.Shared, tooldata.Always, tooldata.Standard, tooldata.Show(tooldata.Load, "加载工具", tooldata.Generic, tooldata.NoActivity)).WithReceipt(tooldata.TrustedReceipt), []rttool.Field{{Name: "paths", Kind: "string_array", Required: true}}, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
		var paths []string
		if json.Unmarshal(a["paths"], &paths) != nil || len(paths) == 0 || len(paths) > 16 {
			return nil, rttool.InputError("provide 1 to 16 namespace paths")
		}
		result := discovery.Load{}
		seen := map[string]bool{}
		specs := r.Specs(ctx, work.Work)
		for _, path := range paths {
			if seen[path] {
				continue
			}
			seen[path] = true
			description := namespaceDescription(ctx, path)
			if description == "" {
				description = promptdata.Resolve(ctx, "discovery/namespace-description")
			}
			group := discovery.Schema{Namespace: path, Description: description, Functions: []discovery.Function{}}
			for _, spec := range specs {
				if spec.Name != discovery.LoadToolNamespace && r.Entries.Get(spec.Name).Namespace() == path {
					group.Functions = append(group.Functions, discovery.Function{Name: spec.Name, Description: spec.Description, Parameters: spec.Parameters})
				}
			}
			if len(group.Functions) == 0 {
				return nil, rttool.InputError("tool namespace is unavailable in this task")
			}
			result = append(result, discovery.Envelope{Type: "tool", Tool: group})
		}
		return result, nil
	})
	entry.Validate = namespaceArguments
	r.Entries.Set(discovery.LoadToolNamespace, entry)
}

// Some providers serialize the paths array twice. Only unwrap this read-only
// discovery argument, then run the same schema and namespace checks.
func namespaceArguments(fields []rttool.Field, call rttool.Call) (rttool.Arguments, error) {
	args, err := rttool.DecodeArguments(call.Arguments, rttool.MaxToolArguments)
	if err != nil {
		return nil, err
	}
	if encoded := args.Text("paths"); encoded != "" && json.Valid([]byte(encoded)) {
		args["paths"] = json.RawMessage(encoded)
	}
	return rttool.ValidateArguments(fields, args)
}

func namespaceDescription(ctx context.Context, name string) string {
	switch name {
	case "avatar", "sticker", "mailbox", "setup":
		return promptdata.Resolve(ctx, "discovery/"+name+"-namespace")
	}
	return ""
}

// Namespaces derives discovery from the same role, installation and provider
// checks as execution schemas. It never advertises the reference-only inventory.
func (r *Dispatcher) Namespaces(ctx context.Context, work workdata.Work) []assistantdata.Namespace {
	groups := map[string][]string{}
	for _, spec := range r.Specs(ctx, work) {
		if spec.Name != discovery.LoadToolNamespace {
			name := r.Entries.Get(spec.Name).Namespace()
			groups[name] = append(groups[name], spec.Name)
		}
	}
	result := make([]assistantdata.Namespace, 0, len(groups))
	for name, names := range groups {
		sort.Strings(names)
		group := assistantdata.Namespace{Name: name, Tools: names, Description: namespaceDescription(ctx, name)}
		result = append(result, group)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].Name < result[j].Name })
	return result
}

// DeferredSpecs filters schemas only. The existing executor remains responsible
// for authorization and rechecks availability even after a namespace was loaded.
func (r *Dispatcher) DeferredSpecs(ctx context.Context, work workdata.Work, loaded []string) []llm.Tool {
	wanted := map[string]bool{}
	for _, name := range loaded {
		wanted[name] = true
	}
	result := []llm.Tool{}
	for _, spec := range r.Specs(ctx, work) {
		if r.Entries.Get(spec.Name).Resident(work.InteractiveChat()) || wanted[r.Entries.Get(spec.Name).Namespace()] {
			result = append(result, spec)
		}
	}
	return result
}

func (r *Dispatcher) NamespaceGuidance(ctx context.Context, work workdata.Work) string {
	data, _ := json.Marshal(r.Namespaces(ctx, work))
	return promptdata.Resolve(ctx, "discovery/instructions") + string(data) + "\n"
}
