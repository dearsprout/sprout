package tools

import (
	"context"
	"encoding/json"
	"time"

	role "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	voice "github.com/dearsprout/sprout/internal/features/voice/contract"
	work "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
)

const Name = "voice.call_user"

type Caller interface {
	CallUser(context.Context, work.Work, string, voice.Opening) (voice.Incoming, error)
}

func Register(r *role.Registration, caller Caller) {
	if caller == nil {
		return
	}
	r.Add(Name, "tools/voice-call-user", tooldata.Use(tooldata.Change, tooldata.UserDevice, tooldata.Always, voice.RingDuration+15*time.Second,
		tooldata.Show(tooldata.Plain, "拨打语音电话", "正在呼叫你", tooldata.NoActivity)),
		[]rttool.Field{rttool.Required("reason"), rttool.Required("content")}, func(ctx context.Context, w role.Invocation, a rttool.Arguments) (any, error) {
			c, err := caller.CallUser(ctx, w.Work, w.EffectID(), voice.Opening{Reason: a.Text("reason"), Content: a.Text("content")})
			if err != nil {
				return nil, err
			}
			return result(c), nil
		})
}

func result(c voice.Incoming) map[string]string {
	status := c.Status
	if status == voice.Cancelled || status == voice.Unreachable {
		status = "unreachable"
	}
	out := map[string]string{"incoming_id": c.ID, "status": status}
	if status != voice.Answered {
		out["message"] = c.Content
	}
	return out
}

func Recover(ctx context.Context, store any, i role.Invocation) (string, bool, error) {
	s, ok := store.(interface {
		IncomingReceipt(context.Context, work.Work, string) (voice.Incoming, bool, error)
	})
	if !ok || !i.UserDeviceWork() {
		return "", false, nil
	}
	c, found, err := s.IncomingReceipt(ctx, i.Work, i.EffectID())
	if err != nil || !found || c.Status == voice.Ringing {
		return "", false, err
	}
	raw, err := json.Marshal(result(c))
	return string(raw), err == nil, err
}
