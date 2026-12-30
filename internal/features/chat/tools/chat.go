package tools

import (
	"context"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

type Tools struct {
	*assistantdata.Registration
}

func (r *Tools) RegisterQuickReplies() {
	r.Add(chatdata.OfferQuickReplies, "tools/chat-create-options", tooldata.Use(tooldata.Serial, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "准备选项", tooldata.Generic, tooldata.NoActivity)).WithReceipt(tooldata.QuickReplies),
		[]rttool.Field{{Name: "options", Kind: "string_array", Required: true}}, offerQuickReplies)
}

func offerQuickReplies(_ context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
	offer, err := chatdata.ParseQuickReplies(a["options"])
	if err != nil {
		return nil, rttool.InputError(err.Error())
	}
	return offer, nil
}

type Reactor interface {
	React(context.Context, workdata.Work, string, string) (string, error)
}

func (r *Tools) RegisterReaction(s Reactor) {
	emoji := rttool.RequiredLiteral("emoji")
	emoji.Schema = map[string]any{"type": "string", "description": "单个表情，空字符串撤回。"}
	e := assistantdata.MakeEntry("chat.react", "tools/chat-react", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Plain, "贴表情", tooldata.Generic, tooldata.NoActivity).Hidden()), []rttool.Field{
		emoji, rttool.Optional("message_id"), {Name: "finish", Kind: "boolean", Schema: map[string]any{"type": "boolean", "description": "只贴表情就结束本轮时设为 true，不再回复文字。"}},
	}, func(ctx context.Context, i assistantdata.Invocation, args rttool.Arguments) (any, error) {
		id, err := s.React(ctx, i.Work, args.Text("message_id"), args.Text("emoji"))
		if err != nil {
			return nil, err
		}
		return map[string]any{"message_id": id, "emoji": args.Text("emoji"), "finish": args.Boolean("finish")}, nil
	})
	e.Allowed = workdata.Work.ForegroundText
	r.Entries.Set(e.Spec.Name, e)
}
