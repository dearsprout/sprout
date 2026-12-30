package connector

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"strings"

	"github.com/dearsprout/sprout/internal/adapters/connector/mail"
	cc "github.com/dearsprout/sprout/internal/capabilities/connector"
)

func (b *packageBinding) operation(cmd string) string {
	return strings.TrimPrefix(b.pkg.Definition.ID, "apple_") + "." + cmd
}

func (b *packageBinding) prepareLocal(ctx context.Context, input cc.Invocation, method ManifestMethod) (preparedInvocation, error) {
	var plan preparedInvocation
	id := b.pkg.Definition.ID
	operation := b.operation(input.Command)
	write := !strings.HasSuffix(method.ID, ".read")
	if !input.Foreground && !method.BackgroundRead {
		return plan, cc.ErrPermissionDenied
	}
	status, err := b.localStatus(ctx)
	if err != nil || !status.Available {
		return plan, cc.ErrUnavailable
	}
	if !status.RemoteConnected || status.RemoteNeedsReauth {
		return plan, cc.ErrConnect
	}
	if err := input.ValidateBuiltin(operation); err != nil {
		return plan, err
	}
	tree, err := b.localPermissions(ctx, "", nil)
	if err != nil {
		return plan, cc.ErrUnavailable
	}
	mode, err := tree.InvocationMode(method.ID, method.Permission, input.Foreground && input.IgnoreOverrides)
	if err != nil {
		return plan, err
	}
	cmd := packageCommand{Connector: id, Command: input.Command, Method: method.ID, Arguments: input.Arguments, permissionMode: mode, credentialRevision: status.credentialRevision}
	if b.local.providers[id] == nil {
		cmd.device = cc.DeviceRequest{Capability: b.capability(), Operation: operation, Input: input.Arguments, Write: write}
		target, live, err := b.local.target(ctx, cmd.device, input.InstallationID, input.Foreground)
		if err != nil {
			return plan, err
		}
		cmd.installation = target.Installation
		cmd.live = live
		cmd.credentialRevision = target.UpdatedAt.String()
	}
	raw, _ := json.Marshal([]any{cmd, cmd.installation, cmd.credentialRevision, cmd.live, input.Foreground, mode, tree.Revision})
	summary := b.pkg.Definition.Name + " · " + method.Name
	var detail struct{ Title, Span string }
	_ = json.Unmarshal(input.Arguments, &detail)
	if detail.Title != "" {
		summary += " · " + strings.Join(strings.Fields(detail.Title), " ")
	}
	if detail.Span == "future" {
		summary += "（包括之后的重复日程）"
	}
	if len([]rune(summary)) > 160 {
		summary = string([]rune(summary)[:160])
	}
	var resolvedMail json.RawMessage
	if id == "mail" && write && mode != "deny" {
		request := mail.Command{Command: cmd.Command, Method: cmd.Method, Arguments: cmd.Arguments, Revision: cmd.credentialRevision}
		summary, err = b.local.providers[id].mail.Prepare(ctx, &request)
		cmd.mailPlan = request.Plan
		if err != nil {
			return plan, mail.Failure(err)
		}
		if cmd.mailPlan != nil {
			d := cmd.mailPlan
			resolvedMail, err = json.Marshal(map[string]any{"from": d.From, "to": d.To, "cc": d.Cc, "bcc": d.Bcc, "subject": d.Subject, "body": d.Body, "attachments": d.Files})
			if err != nil {
				return plan, cc.ErrInvalidInvocation
			}
			digest := d.Binding()
			raw = append(raw, digest[:]...)
		}
	}
	return preparedInvocation{InvocationPlan: cc.InvocationPlan{ResolvedMail: resolvedMail, Digest: sha256.Sum256(raw), Mode: mode, Method: method.ID, Summary: summary, BackgroundRead: !input.Foreground && method.BackgroundRead}, command: cmd, binding: b}, nil
}

func (l *builtins) target(ctx context.Context, r cc.DeviceRequest, bound string, foreground bool) (cc.DeviceCapability, bool, error) {
	rows, err := l.store.DeviceCapabilities(ctx, "", r.Capability)
	if err != nil {
		return cc.DeviceCapability{}, false, cc.ErrUnavailable
	}
	l.hub.mu.Lock()
	defer l.hub.mu.Unlock()
	var online, snapshot cc.DeviceCapability
	for _, d := range rows {
		if !d.Available() {
			continue
		}
		if d.SyncedAt != nil && (snapshot.Installation == "" || d.Installation == bound) {
			snapshot = d
		}
		p := l.hub.polls[d.Installation]
		if !p.online() {
			continue
		}
		if d.Installation == bound {
			online = d
			break
		}
		if online.Installation == "" || p.last.After(l.hub.polls[online.Installation].last) {
			online = d
		}
	}
	if online.Installation != "" && (foreground || r.Capability == "maps") {
		return online, true, nil
	}
	if !r.Write && snapshot.Installation != "" {
		return snapshot, false, nil
	}
	return cc.DeviceCapability{}, false, cc.ErrOffline
}

func (b *packageBinding) runLocal(ctx context.Context, in packageCommand) (json.RawMessage, error) {
	if p := b.local.providers[in.Connector]; p != nil {
		return p.invoke(ctx, in)
	}
	if !in.live {
		raw, synced, err := b.local.store.DeviceSnapshot(ctx, in.installation, in.device.Capability)
		if err != nil {
			return nil, cc.ErrOffline
		}
		return in.device.SnapshotOutput(raw, synced)
	}
	h := b.local.hub
	h.mu.Lock()
	rows, err := b.local.store.DeviceCapabilities(ctx, in.installation, in.device.Capability)
	if err != nil || len(rows) != 1 || !rows[0].Available() || rows[0].UpdatedAt.String() != in.credentialRevision || ctx.Err() != nil {
		h.mu.Unlock()
		return nil, cc.ErrPermissionDenied
	}
	req := h.enqueueLocked(in.installation, in.device)
	h.mu.Unlock()
	if req == nil {
		return nil, cc.ErrOffline
	}
	result, err := h.await(ctx, req)
	if err != nil {
		return nil, err
	}
	output, err := in.device.LiveOutput(result)
	if errors.Is(err, cc.ErrResponseWithheld) && in.device.Write {
		return nil, errors.Join(cc.ErrInvocationUnknown, cc.ErrDeviceUnknown, cc.ErrResponseWithheld)
	}
	return output, err
}
