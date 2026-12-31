package roles

import (
	"context"
	"errors"
	"strings"

	skills "github.com/dearsprout/sprout/internal/capabilities/skill"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	productsecurity "github.com/dearsprout/sprout/internal/features/safeguards"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	retry "github.com/dearsprout/sprout/internal/runtime/agent/retry"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	rendered "github.com/dearsprout/sprout/internal/runtime/prompt"
	securitycontract "github.com/dearsprout/sprout/internal/security/review"
)

func (r *services) Explore(ctx context.Context, discovery bool) error {
	r.Mailboxes()
	r.OnFailure(r.Incomplete)
	r.Agent.Budget.MaxDiscovery = r.Agent.Budget.MaxSteps
	r.Agent.Output = &runagent.OutputSpec{Final: &runagent.FinalPolicy{
		Attempts: 2, Choice: llm.ToolChoice{Mode: "none"},
		Prompts: []rendered.Block{{Body: promptdata.Resolve(ctx, "session/budget-summary")}},
		Repair:  []rendered.Block{{Body: promptdata.Resolve(ctx, "session/budget-summary-repair")}},
		Project: func(ctx context.Context, s runagent.Snapshot) ([]runagent.Item, error) {
			return SummaryEvidence(s.Items), nil
		},
	}, Validate: func(ctx context.Context, item runagent.Item) (runagent.Validation, error) {
		if len(item.Calls()) > 0 {
			return runagent.Validation{Hint: "summary_attempted_tools"}, nil
		}
		if strings.TrimSpace(item.Text()) == "" {
			return runagent.Validation{Hint: "summary_empty"}, nil
		}
		return runagent.Validation{}, nil
	}}
	r.Agent.AddDynamic(runagent.Fragment{ID: "budget", EachTurn: true}, func(ctx context.Context, in rendered.RenderInput) (string, error) {
		s := runagent.Current(ctx)
		warning := ""
		if s.Cursor.StepLimit(r.Agent.Budget)-s.Cursor.Steps <= 2 {
			warning = promptdata.Resolve(ctx, "session/budget-warning")
		}
		return warning, nil
	})
	return r.DeclareTools(ctx, discovery)
}

func (r *services) Incomplete(ctx context.Context, e hook.Payload) (hook.Decision, error) {
	reason, work, view := e.Failure, r.Work, r.Resume(ctx)
	if view.Cursor.Rejection != "" {
		reason = errors.New(view.Cursor.Rejection)
	}
	// Do not expose raw tool effects as an unchecked fallback after a classifier
	// rejects the context/output or cannot finish its check.
	if securitycontract.IsFailure(reason) && work.Kind == workdata.KindChat && !work.DelegationContinuation {
		return hook.Decision{}, r.Store.Finish(ctx, work, productsecurity.FailureMessage(ctx, reason), reason.Error())
	}
	var uncertain string
	confirmed, unknown := runagent.Effects(view.Items)
	if c, ok := view.Cursor.EffectInFlight(); ok {
		unknown = append(unknown, c.Name)
	}
	if len(unknown) > 0 {
		uncertain = "有操作已开始执行，结果尚未确认。请先核对当前状态，再决定是否重试。"
	}
	effects, browserEffects := VisibleEffects(confirmed)
	var notice string
	if work.InteractiveChat() {
		switch retry.TerminalReason(reason) {
		case retry.QuotaExhausted:
			notice = "这次没能完成回复，请稍后重试。"
		case retry.RetryAfterExceeded:
			notice = "模型服务暂时不可用，请稍后重试或切换模型。"
		}
	}
	var externalFailure interface{ UserMessage() string }
	if work.InteractiveChat() && errors.As(reason, &externalFailure) {
		notice = externalFailure.UserMessage()
	}
	if len(effects) == 0 && uncertain == "" && !browserEffects && !view.Cursor.Finalizing {
		return hook.Decision{}, r.Store.Finish(ctx, work, notice, reason.Error())
	}
	answer := uncertain
	if browserEffects || view.Cursor.Finalizing {
		answer = promptdata.Resolve(ctx, "session/incomplete-answer")
		if uncertain != "" {
			answer += "\n\n" + uncertain
		}
	}
	if len(effects) > 0 {
		answer = "部分操作已经完成，但没能整理完最后的回复。"
		for _, effect := range effects {
			name, _, _ := strings.Cut(effect, " ")
			switch name {
			case "avatar.create":
				answer = "头像已生成，可以在这里查看。我没能写完最后的回复。"
			case "image.generate", "video.generate", "file.write", "file.edit", "file.apply_patch", "tool.exec":
				answer = "文件已生成或更新，但没能整理完最后的回复。"
			case "cron.create":
				answer = "定时任务已创建，但没能写完最后的回复。"
			}
		}
		if uncertain != "" {
			answer += "\n\n" + uncertain
		}
	}
	if errors.Is(reason, skills.ErrUnavailable) {
		answer = "本轮使用的技能已停用、权限已撤销或内容已更新，已停止继续执行。\n\n" + answer
	}
	if notice != "" && retry.TerminalReason(reason) != retry.QuotaExhausted {
		answer = notice + "\n\n" + answer
	}
	if work.CanCoordinate() {
		// A failed coordinator must release its remaining children. Preserve
		// confirmed effects in the private failure report for its parent.
		return hook.Decision{}, r.Store.Finish(ctx, work, "", reason.Error()+"\n"+answer)
	}
	return hook.Decision{}, r.Store.Finish(ctx, work, identitydata.SoulNotice(answer, view.Items, r.Paths), reason.Error())
}
