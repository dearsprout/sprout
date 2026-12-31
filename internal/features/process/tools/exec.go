package tools

import (
	"context"
	"fmt"
	"time"

	execcontract "github.com/dearsprout/sprout/internal/capabilities/sandbox/exec"
	processdata "github.com/dearsprout/sprout/internal/features/process/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

func (r *Tools) registerExec() {
	// A JSON escape can take six bytes. ParseInvocation enforces decoded limits.
	const argumentLimit = 256 << 10
	commandField := rttool.RequiredLiteral("command")
	commandField.MaxBytes = argumentLimit
	fields := []rttool.Field{commandField, rttool.Optional("purpose"), rttool.Optional("workdir"), {Name: "yield_ms", Kind: "integer"}}
	entry := assistantdata.MakeEntry("process.exec", "tools/process-exec", tooldata.Use(tooldata.Change, tooldata.UserCommand, tooldata.Interactive, 125*time.Second, tooldata.Show(tooldata.Command, "运行本机命令", tooldata.Generic, tooldata.NoActivity)).WithBinding(tooldata.CommandBinding), fields, func(ctx context.Context, w assistantdata.Invocation, _ rttool.Arguments) (any, error) {
		reply, err := r.ProcessControls.ExecModel(ctx, w.Work, w.Call)
		return assistantdata.TextResult(reply), processControlError(err)
	})
	entry.ArgumentLimit = argumentLimit
	entry.Allowed = workdata.Work.CanExecuteCommand
	entry.Approval = func(_ context.Context, _ workdata.Work, call rttool.Call, args rttool.Arguments) (permissions.Action, error) {
		command, dir := args.Text("command"), args.Text("workdir")
		parsed, err := execcontract.ParseInvocation(command, dir)
		if err != nil {
			if len(command) > execcontract.MaxCommandBytes {
				return permissions.Action{}, rttool.InputError(fmt.Sprintf("命令过长，最多 %d 字节。请用 file.write 把脚本写入工作区文件，再运行该文件。", execcontract.MaxCommandBytes))
			}
			if len(dir) > execcontract.MaxWorkdirBytes {
				return permissions.Action{}, rttool.InputError(fmt.Sprintf("工作目录过长，最多 %d 字节。", execcontract.MaxWorkdirBytes))
			}
			return permissions.Action{}, rttool.InputError("命令不能为空，命令和工作目录不能包含 NUL，工作目录不能包含换行符或制表符。")
		}
		if ms := args.Integer("yield_ms"); ms < 0 || ms > 120000 {
			return permissions.Action{}, rttool.InputError("yield_ms must be between 0 and 120000")
		}
		return permissions.Action{Category: permissions.Exec, Name: "process.exec", ScopeID: "exec", Origin: "local", Sensitive: true,
			ExecReview: processdata.CommandReview(parsed), Summary: command, Arguments: call.Arguments, Digest: [32]byte(processdata.CallDigest(call))}, nil
	}
	r.Entries.Set("process.exec", entry)
}
