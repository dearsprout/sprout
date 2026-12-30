package chat

import (
	"context"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
)

func replyAttachmentContext(ctx context.Context, ref chatdata.ReplyTo, item artifactsdata.Artifact) string {
	if item.MediaType != artifactsdata.VideoMediaType {
		return replyImageContext(ctx, ref, item.Path)
	}
	var text strings.Builder
	fmt.Fprintf(&text, strings.TrimSpace(promptdata.Resolve(ctx, "session/reply-video")),
		ref.MessageID, path.Base(item.Path), artifactsdata.VideoDurationLabel(item.DurationMS), ref.ArtifactID)
	if len(ref.Times) != 0 {
		line := strings.TrimSpace(promptdata.Resolve(ctx, "session/reply-video-time"))
		for n, seconds := range ref.Times {
			text.WriteByte('\n')
			fmt.Fprintf(&text, line, n+1, strconv.FormatFloat(seconds, 'g', -1, 64))
		}
	}
	return text.String()
}

func replyImageContext(ctx context.Context, ref chatdata.ReplyTo, path string) string {
	var text strings.Builder
	if c := ref.Candidate; c != nil {
		fmt.Fprintf(&text, promptdata.Resolve(ctx, "session/reply-avatar"), ref.MessageID, c.Number, c.Title, c.ID)
		if len(ref.Points) == 0 {
			return strings.TrimSpace(text.String())
		}
		text.WriteString("\n")
	}
	fmt.Fprintf(&text, promptdata.Resolve(ctx, "session/reply-image"), ref.MessageID, ref.ArtifactID, path, ref.ArtifactID)
	if len(ref.Points) != 0 {
		text.WriteString("\n")
		text.WriteString(strings.TrimSpace(promptdata.Resolve(ctx, "session/reply-points")))
		for i, p := range ref.Points {
			fmt.Fprintf(&text, "\n%d. 横向 %.2f%%，纵向 %.2f%%", i+1, p.X*100, p.Y*100)
		}
	}
	return strings.TrimSpace(text.String())
}

// Keep the original user upload from reappearing alongside the selected image
// or in later turns. Other attachments continue to use their ordinary budget.
func prepareReplyHistory(ctx context.Context, current *chatdata.ReplyImage, history []chatdata.Message) {
	referenced := make(map[string]bool)
	if current != nil {
		referenced[current.ArtifactID] = true
	}
	for i := range history {
		m := &history[i]
		if ref := m.ReplyTo; ref != nil && ref.ReplyImage != nil {
			referenced[ref.ArtifactID] = true
			if m.ReplyAttachment.Path != "" {
				m.Text += "\n\n" + replyAttachmentContext(ctx, *ref, m.ReplyAttachment)
			}
		}
	}
	for i := range history {
		m := &history[i]
		if len(m.Attachments) == 0 {
			continue
		}
		m.Attachments = slices.DeleteFunc(m.Attachments, func(a artifactsdata.Artifact) bool {
			if a.MediaType == artifactsdata.VideoMediaType {
				m.Text += fmt.Sprintf("\n[视频 %q，%s，读取路径 artifact:%s]", a.Name, artifactsdata.VideoDurationLabel(a.DurationMS), a.ID)
				return true
			}
			if m.Role != "user" || !referenced[a.ID] || !strings.HasPrefix(a.MediaType, "image/") {
				return false
			}
			m.Text += fmt.Sprintf("\n[图片：%q，读取路径 artifact:%s]", a.Name, a.ID)
			return true
		})
	}
}
