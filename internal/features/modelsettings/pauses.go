package modelsettings

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

type PauseRepository interface {
	ModelPauses(context.Context) ([]data.Pause, error)
	SaveModelPause(context.Context, data.Pause, string) error
}

type accountState struct {
	pause   data.Pause
	notice  string
	next    atomic.Int64
	probing bool
}
type bindings map[string]*accountState

// Availability is shared by all routes in a generation. Queue admission
// reads a published deadline without taking the lock inside a DB transaction.
type Availability struct {
	mu     sync.Mutex
	routes atomic.Pointer[bindings]
	config Configuration
	repo   PauseRepository
	now    func() time.Time
}

func OpenAvailability(ctx context.Context, repo PauseRepository, c Configuration, stamp int64) (*Availability, error) {
	states, err := repo.ModelPauses(ctx)
	if err != nil {
		return nil, err
	}
	g := &Availability{repo: repo, now: time.Now}
	g.Install(c, stamp)
	active := *g.routes.Load()
	for _, p := range states {
		a := active[p.Account]
		if a == nil || p.Stamp != stamp || a.pause.Account != p.Account {
			if err = repo.SaveModelPause(ctx, data.Pause{Account: p.Account}, ""); err != nil {
				return nil, err
			}
			continue
		}
		a.pause = p
		a.next.Store(p.Next)
	}
	return g, nil
}

func pauseNotice(a Account) string {
	var names []string
	for _, role := range a.Roles {
		name := map[data.Role]string{data.Main: "聊天", data.Background: "后台处理", data.Summary: "摘要", data.Browser: "浏览", data.Image: "图片生成", data.Video: "视频生成", data.Speech: "听写", data.Synthesis: "语音播报", data.Call: "通话"}[role]
		if name != "" && !slices.Contains(names, name) {
			names = append(names, name)
		}
	}
	if len(names) == 0 {
		names = []string{"模型调用"}
	}
	return "这个模型账号的额度已用完，" + strings.Join(names, "、") + "暂时受影响。使用该账号的后台任务已暂停，额度恢复后会自动继续。"
}

func (g *Availability) save(a *accountState) {
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	if err := g.repo.SaveModelPause(ctx, a.pause, a.notice); err != nil {
		slog.Error("could not save model availability", "account", a.pause.Account)
	}
}

func (g *Availability) Install(c Configuration, stamp int64) {
	if g == nil {
		return
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	active := bindings{}
	old := bindings{}
	if p := g.routes.Load(); p != nil {
		old = *p
	}
	for _, acct := range c.Accounts {
		a := old[acct.ID]
		for _, id := range acct.ProviderIDs {
			current, prior := c.Connections[id], g.config.Connections[id]
			if current.APIKey != prior.APIKey || current.BaseURL != prior.BaseURL {
				a = nil
			}
		}
		if a == nil || a.pause.Account != acct.ID {
			a = &accountState{pause: data.Pause{Account: acct.ID}}
		}
		a.notice = pauseNotice(acct)
		a.pause.Stamp = stamp
		if a.pause.Delay != 0 {
			g.save(a)
		}
		for _, id := range acct.ProviderIDs {
			active[id] = a
		}
	}
	for id, a := range old {
		if id == a.pause.Account && active[id] != a && a.pause.Delay != 0 {
			a.pause.Delay = 0
			g.save(a)
		}
	}
	g.config = c
	g.routes.Store(&active)
}

func (g *Availability) Available(ref string) bool {
	if g == nil {
		return true
	}
	id, _, _ := strings.Cut(ref, "/")
	a := (*g.routes.Load())[id]
	return a == nil || a.next.Load() <= g.now().Unix()
}

// Bind pins the credential lifetime along with the provider. Late replies
// from retired connections cannot change the replacement account's state.
type Route struct {
	gate  *Availability
	id    string
	state *accountState
}

func (g *Availability) Bind(id string) Route {
	if g == nil {
		return Route{}
	}
	return Route{g, id, (*g.routes.Load())[id]}
}

func (r Route) Start(ctx context.Context) (func(error) error, error) {
	g, a := r.gate, r.state
	bg := quota.IsBackground(ctx)
	probe := false
	if a != nil && bg {
		g.mu.Lock()
		if (*g.routes.Load())[r.id] == a && a.pause.Delay != 0 {
			if a.probing || g.now().Unix() < a.pause.Next {
				g.mu.Unlock()
				return nil, quota.Suspend(ctx, r.id)
			}
			a.probing = true
			a.next.Store(1<<63 - 1)
			probe = true
		}
		g.mu.Unlock()
	}
	return func(err error) error {
		if a == nil {
			return err
		}
		depleted := quota.IsExhausted(err) || errors.Is(err, media.ErrImageQuota) || errors.Is(err, media.ErrVideoQuota)
		g.mu.Lock()
		defer g.mu.Unlock()
		if (*g.routes.Load())[r.id] != a {
			return err
		}
		if probe {
			a.probing = false
		}
		switch {
		case err == nil && a.pause.Delay != 0:
			a.pause.Delay, a.pause.Next = 0, 0
		case probe && err != nil && a.pause.Delay != 0:
			a.pause.Delay = min(3600, a.pause.Delay*2)
			a.pause.Next = g.now().Unix() + a.pause.Delay
		case depleted && a.pause.Delay == 0:
			a.pause.Delay = 300
			a.pause.Next = g.now().Unix() + a.pause.Delay
		default:
			if bg && depleted {
				return quota.Suspend(ctx, r.id)
			}
			return err
		}
		a.next.Store(a.pause.Next)
		var timed interface{ QuotaReset() time.Time }
		if depleted && errors.As(err, &timed) && timed.QuotaReset().After(g.now()) {
			a.pause.Next = timed.QuotaReset().Unix()
			a.next.Store(a.pause.Next)
		}
		g.save(a)
		if bg && err != nil {
			return quota.Suspend(ctx, r.id)
		}
		return err
	}, nil
}

// Report handles asynchronous streams, which are always user-initiated.
func (r Route) Report(err error) {
	done, _ := r.Start(context.Background())
	done(err)
}

// ResumeAt is the next permitted background probe, never the in-flight sentinel.
func (g *Availability) ResumeAt(id string) *time.Time {
	if g == nil {
		return nil
	}
	g.mu.Lock()
	defer g.mu.Unlock()
	if a := (*g.routes.Load())[id]; a != nil && a.pause.Delay != 0 {
		v := time.Unix(a.pause.Next, 0).UTC()
		return &v
	}
	return nil
}
