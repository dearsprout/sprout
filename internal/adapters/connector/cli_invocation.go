package connector

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func (b *packageBinding) prepareCLI(ctx context.Context, in cc.Invocation) (preparedInvocation, error) {
	var plan preparedInvocation
	r := b.cli
	if in.Command != "" || in.AccountID != "" || in.Arguments != nil {
		return plan, cc.ErrInvalidInvocation
	}
	method, err := in.MatchCLI(b.pkg.Commands, r.Options.Deny)
	if err != nil {
		return plan, err
	}
	read := b.pkg.Methods[method].BackgroundRead
	if !in.Foreground && !read {
		return plan, cc.ErrPermissionDenied
	}
	status := r.StatusLocked(ctx, false)
	if !status.Available {
		if !r.Unchanged() {
			return plan, cc.ErrPermissionDenied
		}
		return plan, cc.ErrUnavailable
	}
	if !status.RemoteConnected || status.RemoteNeedsReauth {
		return plan, cc.ErrConnect
	}
	tree, err := b.localPermissions(ctx, "", nil)
	if err != nil {
		return plan, cc.ErrUnavailable
	}
	mode, label := "ask", "未匹配"
	if method != "" {
		mode, err = tree.InvocationMode(method, b.pkg.Methods[method].Permission, in.Foreground && in.IgnoreOverrides)
		if err != nil {
			return plan, err
		}
		label = method + " · " + b.pkg.Methods[method].Name
	}
	if !in.Foreground && mode != "allow" {
		return plan, cc.ErrPermissionDenied
	}
	cmd := packageCommand{Connector: r.ID, Binary: r.Program, Method: method, argv: slices.Clone(in.Argv)}
	args, _ := json.Marshal(cmd.argv)
	if len(args) > 14<<10 || guard.InspectCLI(args) != nil || slices.ContainsFunc(cmd.argv, func(arg string) bool {
		key, _, _ := strings.Cut(arg, "=")
		return strings.HasPrefix(key, "--") && guard.CLISecretField.MatchString(key[2:])
	}) {
		return plan, cc.ErrInvalidInvocation
	}
	wire, _ := json.Marshal([]any{cmd, r.Digest, cmd.argv, mode, tree.Revision, in.Foreground, r.Generation})
	return preparedInvocation{binding: b, command: cmd, InvocationPlan: cc.InvocationPlan{
		Digest: sha256.Sum256(wire), Mode: mode, Method: method, Binary: r.Binary, BackgroundRead: !in.Foreground && read,
		Summary: b.pkg.Definition.Name + " · " + r.Binary + " " + string(args) + " · " + label,
	}}, nil
}
