package external

import (
	"context"
	"crypto/sha256"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
)

func (x *run) renderInput() prompt.RenderInput {
	ri := prompt.RenderInput{Principal: x.in.Scope.Principal, Origin: x.in.Scope.Origin, Tools: map[string]bool{}}
	for _, d := range x.host.List() {
		ri.Tools[d.Name] = true
	}
	return ri
}

func (x *run) finalBlocks() []prompt.Block {
	f := x.finalPolicy()
	if x.cp.FinalAttempts > 1 {
		return append(slices.Clone(f.Prompts), f.Repair...)
	}
	return f.Prompts
}

func (x *run) systemInstructions() (string, error) {
	ri := x.renderInput()
	if x.state.Plan == nil {
		if x.cp.Finalizing {
			return prompt.Render(x.finalBlocks(), ri)
		}
		return prompt.Render(agent.WithGuidance(x.a.Prompts, x.items), ri)
	}
	// Freeze the initial filter even across a restart after discovery.
	// Actual declarations and authorization continue to use the current set.
	if x.state.BaseTools == nil {
		x.state.BaseTools = make([]string, 0, len(ri.Tools))
		for _, d := range x.host.List() {
			x.state.BaseTools = append(x.state.BaseTools, d.Name)
		}
	} else {
		clear(ri.Tools)
		for _, name := range x.state.BaseTools {
			ri.Tools[name] = true
		}
	}
	return prompt.Render(x.a.Prompts, ri)
}

// Compute the delta only after Open has selected or replaced the handle.
// Nothing from this render enters either cursor until Prompt succeeds.
func (x *run) promptInput(ctx context.Context) (Input, error) {
	ri := x.renderInput()
	if x.state.Plan == nil {
		if x.cp.Finalizing {
			return x.input(ctx, "")
		}
		_, parts, err := agent.Render(x.snapshot(ctx), nil, ri, x.a.Dynamic)
		if err != nil {
			return Input{}, err
		}
		return x.input(ctx, strings.Join(parts, "\n"))
	}

	old := x.state.Fragments
	next := make(map[string]string)
	var changes []string
	add := func(f agent.Fragment, body string) {
		if body == "" {
			return
		}
		sum := fmt.Sprintf("%x", sha256.Sum256([]byte(body)))
		next[f.ID] = sum
		if f.EachTurn {
			changes = append(changes, "["+f.ID+" 仅本轮] "+body)
		} else if sum != old[f.ID] {
			changes = append(changes, "["+f.ID+"] "+body)
		}
	}
	if x.cp.Finalizing {
		body, err := prompt.Render(x.finalBlocks(), ri)
		if err != nil {
			return Input{}, err
		}
		add(agent.Fragment{ID: "final", EachTurn: true}, body)
	} else {
		view := x.snapshot(ctx)
		for i, render := range x.a.Dynamic {
			f := x.a.Fragments[i]
			if f.ID == "" {
				f.ID = strconv.Itoa(i)
			}
			body, err := render(view, ri)
			if err != nil {
				return Input{}, err
			}
			add(f, body)
		}
		blocks := agent.WithGuidance(x.a.Prompts, x.items)
		for _, b := range blocks[len(x.a.Prompts):] {
			body, err := prompt.Render([]prompt.Block{b}, ri)
			if err != nil {
				return Input{}, err
			}
			add(agent.Fragment{ID: "guide/" + b.ID}, body)
		}
	}
	for _, id := range slices.Sorted(maps.Keys(old)) {
		if _, ok := next[id]; !ok {
			changes = append(changes, "["+id+"] 已失效")
		}
	}
	var tail string
	if len(changes) > 0 {
		tail = "同名片段以最新一份为准。\n" + strings.Join(changes, "\n")
	}
	x.rendered = next
	return x.input(ctx, tail)
}
