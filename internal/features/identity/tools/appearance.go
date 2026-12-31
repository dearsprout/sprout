package tools

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"path"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/features/identity"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
)

type currentAppearance struct {
	Description string            `json:"description"`
	Images      map[string]string `json:"image_paths,omitempty"`
	Videos      map[string]string `json:"video_paths,omitempty"`
	Unavailable []string          `json:"unavailable_paths,omitempty"`
}

func (a *Avatars) appearance(ctx context.Context, s data.AvatarState, recent []data.Candidate) currentAppearance {
	out := currentAppearance{Images: map[string]string{}, Videos: map[string]string{}}
	var builtin map[string]string
	if s.ImagePath == "" {
		// Failed slots are reported individually through unavailable_paths.
		builtin, _ = identity.SyncDefaultMedia(a.workspace)
		out.Description = prompts.Resolve(ctx, "avatar/default-description")
	} else if s.Job != nil && s.Job.CandidateID != "" {
		id := s.Job.CandidateID
		var info data.CandidateInfo
		for _, c := range recent {
			if c.ID == id {
				info = c.CandidateInfo
				break
			}
		}
		if info.ID == "" {
			if c, err := a.store.AvatarCandidate(ctx, id); err == nil {
				info = c.CandidateInfo
			}
		}
		out.Description = strings.TrimSpace(info.Title + " " + info.Summary)
	}
	if out.Description == "" {
		out.Description = a.describeUpload(ctx, s.ImagePath)
	}
	save := func(key, asset, part, theme string) {
		src, actual := identity.Slot(s, asset, part, theme)
		if src == "" || actual != theme {
			return
		}
		if theme == "dark" {
			key += "_dark"
		}
		dest := out.Images
		if part == "video" {
			dest = out.Videos
		}
		p := builtin[src]
		if !strings.HasPrefix(src, "assets/avatar/reference/") {
			p = a.workspaceCopy(src)
		}
		if p != "" {
			dest[key] = p
		} else {
			out.Unavailable = append(out.Unavailable, key+"."+part)
		}
	}
	for _, theme := range []string{"light", "dark"} {
		save("main", "portrait.base", "still", theme)
		for _, name := range data.VideoNames() {
			save(name, "status."+name, "still", theme)
			save(name, "status."+name, "video", theme)
		}
	}
	return out
}

// Never hand an internal asset path to the model or overwrite user files.
func (a *Avatars) workspaceCopy(src string) string {
	if a.workspace == nil {
		return ""
	}
	f, _, err := a.assets.OpenMedia(src)
	if err != nil {
		return ""
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, media.MaxVideoBytes+1))
	if err != nil || len(b) == 0 || len(b) > media.MaxVideoBytes {
		return ""
	}
	sum := sha256.Sum256(b)
	dst := fmt.Sprintf("workspace/avatars/%x%s", sum, path.Ext(src))
	if a.workspace.CreateFile(dst, b) == nil {
		return dst
	}
	existing, _, err := a.workspace.OpenFile(dst)
	if err != nil {
		return ""
	}
	defer existing.Close()
	h := sha256.New()
	if n, err := io.Copy(h, io.LimitReader(existing, int64(len(b)+1))); err == nil && n == int64(len(b)) && string(h.Sum(nil)) == string(sum[:]) {
		return dst
	}
	return ""
}

func (a *Avatars) describeUpload(ctx context.Context, src string) string {
	a.descriptionMu.Lock()
	defer a.descriptionMu.Unlock()
	if a.describedPath == src {
		return a.description
	}
	const unknown = "自定义头像，暂无可靠的外形描述"
	if a.observe == nil {
		return unknown
	}
	b, err := a.assets.Preview(src, 256)
	msg := agent.Text("user", "").WithQuoted(true)
	if err != nil || addImage(&msg, b) != nil {
		return unknown
	}
	text, err := a.observe(ctx, true, observation.Task{Prompt: prompts.Resolve(ctx, "avatar/describe-current"), Input: []agent.Item{msg}, Thinking: llm.ThinkingDisabled, Timeout: 20 * time.Second})
	text = strings.TrimSpace(text)
	if err != nil || text == "" || utf8.RuneCountInString(text) > 200 {
		return unknown
	}
	a.describedPath, a.description = src, text
	return text
}
