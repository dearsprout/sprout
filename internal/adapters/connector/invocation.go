package connector

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/adapters/connector/mail"
	"github.com/dearsprout/sprout/internal/adapters/connector/remote"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

type preparedInvocation struct {
	connectorcontract.InvocationPlan
	command packageCommand
	binding *packageBinding
}

func (c *Catalog) PrepareInvocation(ctx context.Context, id string, input connectorcontract.Invocation) (connectorcontract.InvocationPlan, error) {
	prepared, err := c.prepareInvocation(ctx, id, input)
	return prepared.InvocationPlan, err
}

func (c *Catalog) prepareInvocation(ctx context.Context, id string, input connectorcontract.Invocation) (preparedInvocation, error) {
	var plan preparedInvocation
	entry, err := c.findVisible(ctx, id)
	if err != nil {
		return plan, err
	}
	binding := entry.binding
	if binding == nil || (binding.executor == "" && binding.local == nil) {
		return plan, connectorcontract.ErrUnavailable
	}
	if binding.cli != nil {
		if err := binding.cli.Acquire(ctx); err != nil {
			return plan, err
		}
		defer binding.cli.Release()
		return binding.prepareCLI(ctx, input)
	}
	if input.Argv != nil {
		return plan, connectorcontract.ErrInvalidInvocation
	}
	methodID, ok := binding.pkg.Commands[input.Command]
	method, found := binding.pkg.Methods[methodID]
	if !ok || !found || methodID == "" {
		return plan, connectorcontract.ErrNotFound
	}
	responsePolicy, err := binding.responsePolicy(method)
	if err != nil {
		return plan, err
	}
	arguments := bytes.TrimSpace(input.Arguments)
	if len(arguments) == 0 {
		arguments = []byte("{}")
	}
	if len(arguments) > 128<<10 || arguments[0] != '{' || !json.Valid(arguments) {
		return plan, connectorcontract.ErrInvalidInvocation
	}
	if binding.local != nil {
		input.Arguments = arguments
		return binding.prepareLocal(ctx, input, method)
	}
	status, err := entry.read(ctx)
	if err != nil {
		return plan, err
	}
	if !status.Available {
		return plan, connectorcontract.ErrUnavailable
	}
	if entry.Definition.ManagementKind == connectorcontract.Auth && !status.RemoteConnected {
		return plan, connectorcontract.ErrPermissionDenied
	}
	account := input.AccountID
	accountLabel := ""
	if entry.Definition.ManagementKind == connectorcontract.PolicyOnly && account != "" {
		return plan, connectorcontract.ErrInvalidInvocation
	}
	if entry.Definition.SupportsMultipleAccounts {
		selected, ok := selectAccount(status.Accounts, account)
		if !ok || selected.NeedsReauth {
			return plan, connectorcontract.ErrPermissionDenied
		}
		account = selected.ID
		accountLabel = selected.Name
	} else if status.RemoteNeedsReauth {
		return plan, connectorcontract.ErrPermissionDenied
	}
	methodTree, err := binding.gateway.ReadMethodPermissions(ctx, id)
	if err != nil {
		return plan, err
	}
	ignoreOverrides := input.Foreground && input.IgnoreOverrides
	mode, err := methodTree.InvocationMode(methodID, method.Permission, ignoreOverrides)
	if err != nil {
		return plan, err
	}
	access, err := c.ScopeStatus(ctx, id, methodID, account)
	if err != nil {
		return plan, err
	}
	switch method.ApprovalPolicy {
	case "":
	case "fresh_consent_only", "fresh_consent_or_task_allow":
		if mode == "allow" {
			mode = "ask"
		}
	default:
		return plan, connectorcontract.ErrPermissionDenied
	}
	if access.Status != connectorcontract.Granted {
		return plan, connectorcontract.ErrPermissionDenied
	}
	if input.AccountID != "" && input.AccountID != access.AccountID {
		return plan, connectorcontract.ErrPermissionDenied
	}
	for _, scope := range method.RequiredScopes {
		if access.GrantedScopes == nil || !slices.Contains(*access.GrantedScopes, scope) {
			return plan, connectorcontract.ErrPermissionDenied
		}
	}
	if access.AccountID != "" {
		account = access.AccountID
	}
	if len(method.DataClasses) != 0 && (!remote.AccessAllowed(access, method.Method, account) ||
		(entry.Definition.ManagementKind == connectorcontract.PolicyOnly && account != "")) {
		return plan, connectorcontract.ErrPermissionDenied
	}
	exclusions, err := binding.planDataClassExclusions(ctx, method, account, methodTree)
	if err != nil {
		return plan, err
	}
	command := packageCommand{Connector: id, Binary: binding.pkg.Executable, Service: binding.pkg.CLIService,
		Command: input.Command, Method: methodID, AccountID: account, Arguments: arguments,
		DataClassExclusions: exclusions, permissionMode: mode, ignoreOverrides: ignoreOverrides}
	summary := entry.Definition.Name + " · " + method.Name + " · " + input.Command
	if accountLabel != "" {
		summary += " · " + accountLabel
	} else if entry.Definition.ManagementKind == connectorcontract.Auth {
		summary += " · 默认账号"
	}
	wire, err := json.Marshal(struct {
		Command            packageCommand
		RequiredScopes     []string
		ApprovalPolicy     string
		Mode               string
		PermissionRevision string
		ResponsePolicy     string            `json:",omitempty"`
		DataClassGovernors map[string]string `json:",omitempty"`
	}{command, method.RequiredScopes, method.ApprovalPolicy, mode, methodTree.Revision, responsePolicy,
		binding.pkg.methodDataClasses(method)})
	if err != nil {
		return plan, connectorcontract.ErrInvalidInvocation
	}
	return preparedInvocation{InvocationPlan: connectorcontract.InvocationPlan{
		Digest: sha256.Sum256(wire), Mode: mode, Method: methodID, Account: account,
		Summary: strings.Join(strings.Fields(summary), " ")}, command: command, binding: binding,
	}, nil
}

func (p preparedInvocation) checkApproval(ctx context.Context, digest [sha256.Size]byte, checkPolicy func(context.Context) error) error {
	if p.Mode == "deny" || p.Digest != digest {
		return connectorcontract.ErrPermissionDenied
	}
	if checkPolicy != nil {
		return checkPolicy(ctx)
	}
	return nil
}

// InvokeApproved rechecks the live policy and account after the approval
// transaction. A different plan cannot reuse an earlier authorization.
func (c *Catalog) InvokeApproved(ctx context.Context, id string, input connectorcontract.Invocation, digest [sha256.Size]byte) (json.RawMessage, error) {
	// Keep the final policy check and launch in the same home generation.
	if e, err := c.find(id); err == nil && e.binding != nil && e.binding.cli != nil {
		r := e.binding.cli
		if err := r.Acquire(ctx); err != nil {
			return nil, err
		}
		defer r.Release()
		plan, err := e.binding.prepareCLI(ctx, input)
		if err != nil {
			return nil, err
		}
		if err := plan.checkApproval(ctx, digest, input.CheckPolicy); err != nil {
			return nil, err
		}
		return r.Invoke(ctx, plan.command.Binary, plan.command.Method, plan.command.argv)
	}
	plan, err := c.prepareInvocation(ctx, id, input)
	if err != nil {
		return nil, err
	}
	if id == "mail" && plan.Mode != "deny" && plan.Digest != digest {
		return nil, mail.ErrApprovalChanged
	}
	if err := plan.checkApproval(ctx, digest, input.CheckPolicy); err != nil {
		return nil, err
	}
	return plan.binding.run(ctx, plan.command)
}

func (b *packageBinding) run(ctx context.Context, input packageCommand) (json.RawMessage, error) {
	if b.local != nil {
		return b.runLocal(ctx, input)
	}
	wire, err := json.Marshal(input)
	if err != nil {
		return nil, connectorcontract.ErrInvalidInvocation
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, b.executor)
	cmd.Dir = filepath.Dir(b.executor)
	// The driver supplies its own credential broker. Inheriting the server's
	// environment would hand it unrelated service and model credentials.
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.Stdin = bytes.NewReader(wire)
	cmd.WaitDelay = time.Second
	var output limitedConnectorOutput
	cmd.Stdout = &output
	if err := cmd.Start(); err != nil {
		return nil, connectorcontract.ErrUnavailable
	}
	if err := cmd.Wait(); err != nil {
		return nil, connectorcontract.ErrInvocationUnknown
	}
	body := bytes.TrimSpace(output.Bytes())
	if len(body) == 0 || !json.Valid(body) {
		return nil, connectorcontract.ErrInvocationUnknown
	}
	result, err := readDataClassResult(body, input.DataClassExclusions)
	if err != nil {
		return nil, b.withheldOutcome(input, err)
	}
	if input.Sync != nil {
		// The sync runner validates its control fields before protecting observations.
		return result, nil
	}
	result, err = b.protectResult(ctx, input, result)
	if err == nil {
		err = b.recheckDataClassResponse(ctx, input)
	}
	if err != nil {
		return nil, b.withheldOutcome(input, err)
	}
	return result, nil
}

const maxConnectorOutput = 512 << 10

type limitedConnectorOutput struct{ bytes.Buffer }

func (w *limitedConnectorOutput) Write(p []byte) (int, error) {
	if len(p) > maxConnectorOutput-w.Len() {
		return 0, errors.New("connector output exceeds the limit")
	}
	return w.Buffer.Write(p)
}
