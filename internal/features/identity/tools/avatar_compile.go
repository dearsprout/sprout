package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/features/artifacts"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
)

const maxPromptBytes = 8000

type designInput struct {
	request, mode string
	count         int
	refs          []media.ImageReference
}

func (a *Avatars) input(ctx context.Context, w assistantdata.Invocation, args tool.Arguments) (designInput, error) {
	in := designInput{request: args.Text("user_request"), mode: "create", count: 4}
	if utf8.RuneCountInString(in.request) > 4000 {
		return in, tool.InputError("用户原话最长 4000 字")
	}
	if args.Has("num_options") {
		in.count = int(args.Integer("num_options"))
		if in.count < 1 || in.count > 4 {
			return in, tool.InputError("候选数量须为 1 至 4")
		}
	}
	var sources []string
	if w.Call.Name == "avatar.edit" {
		in.mode, in.count = "edit", 1
		if args.Has("candidate_id") {
			c, err := a.store.AvatarCandidate(ctx, args.Text("candidate_id"))
			if errors.Is(err, record.ErrNotFound) {
				return in, missingCandidate
			}
			if err != nil {
				return in, err
			}
			ref, err := artifacts.PrepareReference(c.Data)
			if err != nil {
				return in, err
			}
			in.refs = append(in.refs, ref)
		} else {
			sources = append(sources, "avatar:current")
		}
		if args.Has("look_image") {
			sources = append(sources, args.Text("look_image"))
		}
	} else if args.Has("reference_images") {
		if json.Unmarshal(args["reference_images"], &sources) != nil || len(sources) < 1 || len(sources) > 2 {
			return in, tool.InputError("请提供 1 至 2 张参考图")
		}
		in.mode = "photo"
	}
	for _, source := range sources {
		ref, err := a.images.ReferenceImage(ctx, w.SessionID, source)
		if err != nil {
			return in, err
		}
		in.refs = append(in.refs, ref)
	}
	return in, nil
}

type designPlan struct {
	Species string         `json:"species"`
	Limbs   *bool          `json:"has_limbs"`
	Style   *bool          `json:"style_locked"`
	Color   *bool          `json:"color_locked"`
	Options []designOption `json:"options"`
	Note    *string        `json:"note"`
}
type designOption struct {
	Title, Summary, Prompt, Species string
	Limbs                           *bool `json:"has_limbs"`
}

func validSpecies(s string) bool {
	switch s {
	case "human", "natural_animal", "anthropomorphic_animal", "object", "mythical", "formless":
		return true
	}
	return false
}

func (p *designPlan) validate(n int, guard string) string {
	if !validSpecies(p.Species) || p.Limbs == nil || p.Style == nil || p.Color == nil {
		return "species 枚举或必填布尔字段无效"
	}
	if p.Note == nil || utf8.RuneCountInString(*p.Note) > 400 {
		return "note 须为不超过 400 字的字符串"
	}
	if len(p.Options) != n {
		return fmt.Sprintf("options 须为 %d 项", n)
	}
	for i := range p.Options {
		o := &p.Options[i]
		if o.Species == "" && o.Limbs == nil {
			o.Species, o.Limbs = p.Species, p.Limbs
		}
		if !validSpecies(o.Species) || o.Limbs == nil {
			return "选项覆盖须同时提供 species 和 has_limbs"
		}
		if strings.TrimSpace(o.Title) == "" || utf8.RuneCountInString(o.Title) > 12 || strings.TrimSpace(o.Summary) == "" || utf8.RuneCountInString(o.Summary) > 40 {
			return "title 须为 1–12 字，summary 须为 1–40 字"
		}
		if strings.TrimSpace(o.Prompt) == "" || strings.ContainsRune(o.Prompt, 0) || len(o.Prompt)+1+len(guard) > maxPromptBytes {
			return fmt.Sprintf("prompt 不能为空或含空字符，最多 %d 字节", maxPromptBytes-1-len(guard))
		}
		o.Prompt += "\n" + guard
	}
	return ""
}

// Some models wrap the requested object in a code fence or a short preamble.
func jsonObject(raw string) []byte {
	start, end := strings.IndexByte(raw, '{'), strings.LastIndexByte(raw, '}')
	if start < 0 || end < start {
		return nil
	}
	return []byte(raw[start : end+1])
}

func addImage(msg *agent.Item, body []byte) error {
	img, _, err := media.PrepareModelImage(body)
	if err != nil {
		return err
	}
	msg.Images = append(msg.Images, img)
	return nil
}

func (a *Avatars) compilerMessage(ctx context.Context, session string, in designInput) (agent.Item, error) {
	profile := data.Profile{Name: data.DefaultName}
	if a.documents != nil {
		p, err := a.documents.Read()
		if err != nil {
			return agent.Item{}, err
		}
		profile = data.Profile{Name: p.Name, Character: p.Character, Vibe: p.Vibe, Emoji: p.Emoji}
	}
	identity, _ := json.Marshal(profile)
	previous, err := a.store.PreviousAvatarOptions(ctx, session)
	if err != nil {
		return agent.Item{}, err
	}
	msg := agent.Text("user", "")
	roles := []string{}
	for i, ref := range in.refs {
		role := "subject"
		if i == 1 {
			role = "look"
		}
		roles = append(roles, fmt.Sprintf("%d: %s", i+1, role))
		if err := addImage(&msg, ref.Data); err != nil {
			return msg, tool.InputError("参考图无法用于图片推理，请换图重试")
		}
	}
	options := make([]map[string]any, 0, len(previous))
	for _, c := range previous {
		o := map[string]any{"number": c.Position, "title": c.Title, "summary": c.Summary, "prompt": c.Prompt}
		if addImage(&msg, c.Thumbnail) == nil {
			o["image"] = len(msg.Images)
		}
		options = append(options, o)
	}
	raw, _ := json.Marshal(options)
	msg.SetText(fmt.Sprintf("<request>%s</request>\n<identity>%s</identity>\n<previous_options>%s</previous_options>\n<mode>%s</mode>\n<option_count>%d</option_count>\n<images>%s</images>", in.request, identity, raw, in.mode, in.count, strings.Join(roles, ", ")))
	return msg, nil
}

func (a *Avatars) compile(ctx context.Context, session string, in designInput) (designPlan, error) {
	if a.observe == nil {
		return designPlan{}, tool.InputError("未配置形象设计所需的文字模型")
	}
	msg, err := a.compilerMessage(ctx, session, in)
	if err != nil {
		return designPlan{}, err
	}
	id := "avatar/compile-text"
	if len(in.refs) > 0 {
		id = "avatar/compile-reference"
	}
	q := observation.Task{Prompt: prompts.Resolve(ctx, id), Input: []agent.Item{msg}, Timeout: 70 * time.Second}
	guard := strings.TrimSpace(prompts.Resolve(ctx, "avatar/guardrails-main"))
	for range 2 {
		raw, err := a.observe(ctx, false, q)
		if err != nil && !errors.Is(err, llm.ErrEmptyReply) {

			var unsupported *llm.CapabilityError
			var route *llm.RouteError
			switch {

			case errors.As(err, &unsupported):
				return designPlan{}, tool.InputError("当前主聊文字模型不支持图片，请切换到支持图片的模型")
			case errors.As(err, &route):
				return designPlan{}, tool.InputError("未配置形象设计所需的文字模型")
			case errors.Is(err, agent.ErrReview):
				return designPlan{}, tool.InputError("形象设计内容被拒，请调整要求后重试")
			}
			return designPlan{}, tool.InputError("形象设计暂时不可用，请稍后重试")
		}
		var plan designPlan
		problem := "须返回合法 JSON 对象"
		if json.Unmarshal(jsonObject(raw), &plan) == nil {
			problem = plan.validate(in.count, guard)
		}
		if problem == "" {
			return plan, nil
		}
		retry := msg
		retry.SetText(msg.Text() + "\n<validation_error>" + problem + "</validation_error>")
		q.Input = []agent.Item{retry}
	}
	return designPlan{}, tool.InputError("形象设计结果格式有误，尚未生图，请重试")
}
