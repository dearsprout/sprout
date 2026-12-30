package chat

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/goals"
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	"github.com/dearsprout/sprout/internal/features/stickers"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/hook"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"github.com/dearsprout/sprout/internal/shared/toolresult"
)

func Chat(ctx context.Context, r *assistantdata.Role) error {
	work := r.Work
	if work.InteractiveChat() {
		r.Agent.AddDynamic(runagent.Fragment{ID: "clock", EachTurn: true}, localClock(r.Store))
	}
	persistent := work.InteractiveChat() && work.VoiceCallID == "" && work.AvatarOutcome == "" && r.Agent.Model.Runtime != "" && r.Agent.Model.Runtime != "builtin"
	// Each occurrence of a setup or connection action matters, even if the
	// next action happens to name the same category or account.
	add := func(f runagent.Fragment, body string) {
		r.Agent.AddDynamic(f, func(context.Context, prompt.RenderInput) (string, error) { return body, nil })
	}
	base := work
	if persistent && work.GoalCategory.Valid() {
		base.GoalCategory = ""
		add(runagent.Fragment{ID: "goal-setup", EachTurn: true}, fmt.Sprintf(promptdata.Resolve(ctx, "session/goal-setup"), work.GoalCategory))
	}
	profile, notes := r.Persona(ctx)
	system := r.SystemPrompt(ctx, base, nil, time.Time{}, profile) + r.PersonaGuidance(ctx, notes)
	if store, ok := r.Store.(interface {
		OnboardingGuidance(context.Context, workdata.Work) (string, error)
	}); ok {
		guidance, err := store.OnboardingGuidance(ctx, work)
		if err != nil {
			return err
		}
		if persistent && guidance != "" {
			add(runagent.Fragment{ID: "onboarding"}, guidance)
		} else {
			system += guidance
		}
	}
	if work.ConnectorContinuation != "" {
		key, name := "session/connector-resume", work.ConnectorContinuation
		if title, ok := strings.CutPrefix(name, chatdata.ModelWaitPrefix); ok {
			key, name = "session/model-resume", title
		} else if fact, ok := strings.CutPrefix(name, setup.InstallWaitPrefix); ok {
			key, name = "session/install-resume", fact
		}
		body := fmt.Sprintf(promptdata.Resolve(ctx, key), name)
		if persistent {
			add(runagent.Fragment{ID: "connector-resume", EachTurn: true}, body)
		} else {
			system += "\n" + body
		}
	}
	if len(work.PendingInstalls) > 0 {
		var notices []string
		for _, pending := range work.PendingInstalls {
			fact, err := json.Marshal(pending.Result)
			if err != nil {
				return err
			}
			notices = append(notices, fmt.Sprintf(promptdata.Resolve(ctx, "session/install-resume"), fact))
		}
		add(runagent.Fragment{ID: "pending-installs", EachTurn: true}, strings.Join(notices, "\n"))
	}
	r.Static(system)
	if work.InteractiveChat() && !work.HasGoalSubgoalIntent() {
		if store, ok := r.Store.(goals.TrackingReader); ok {
			r.Static(goals.TrackingGuidance(ctx))
			r.Agent.AddDynamic(runagent.Fragment{ID: "goals"}, goals.TrackingContext(store, work.SessionID))
		}
	}
	var visible []chatdata.Message
	if work.Resume == nil {
		if err := waitForStickers(ctx, r); err != nil {
			return err
		}
	}
	// A resumed external turn may have to rebuild after a history edit.
	if work.Resume == nil || persistent {
		history, err := r.Store.HistoryForWork(ctx, work, 120)
		if err != nil {
			return fmt.Errorf("prepare conversation history: %w", err)
		}
		visible = history
		prepareReplyHistory(ctx, work.ReplyTo.Image(), history)
		r.Input.History = workdata.ConversationHistory(history)
		if persistent {
			r.Input.Thread = workdata.ThreadInput(work.SessionID, history)
		}
	}
	if work.Resume == nil {
		if err := chatInput(ctx, r); err != nil {
			return err
		}
	}
	if err := r.Explore(ctx, true); err != nil {
		return err
	}
	if work.InteractiveChat() {
		output := r.Agent.Output
		validate := output.Validate
		if work.ForegroundText() {
			output.SilentTool = "chat.react"
		}
		output.Validate = func(ctx context.Context, item runagent.Item) (runagent.Validation, error) {
			items := runagent.Current(ctx).Items
			if len(item.Calls()) == 0 && strings.TrimSpace(item.Text()) == "" {
				if work.ForegroundText() && len(items) > 0 && reactionOnly(items[:len(items)-1], items[len(items)-1]) {
					return runagent.Validation{}, nil
				}
				if store, ok := r.Store.(interface {
					HasArtifactReply(context.Context, workdata.Work) (bool, error)
				}); ok {
					if sent, err := store.HasArtifactReply(ctx, work); err != nil || sent {
						return runagent.Validation{}, err
					}
				}
			}
			return validate(ctx, item)
		}
	}
	if work.InteractiveChat() {
		if err := previousTurn(ctx, r, visible); err != nil {
			return err
		}
	}
	stream(ctx, r)
	r.OnStop(publish(r))
	return nil
}

type replyReader interface {
	MessageReplyContext(context.Context, workdata.Work) (chatdata.ReplyContext, string, error)
}

// Wait before loading both the quoted message and its copy in recent history.
func waitForStickers(ctx context.Context, r *assistantdata.Role) error {
	var ids []string
	if r.Work.StickerID != "" {
		ids = append(ids, r.Work.StickerID)
	}
	if r.Work.ReplyTo != nil && r.Work.ReplyTo.Image() == nil && r.Work.ReplyTo.WidgetID == "" {
		store, ok := r.Store.(replyReader)
		if !ok {
			return recorderr.ErrNotFound
		}
		reply, _, err := store.MessageReplyContext(ctx, r.Work)
		if err != nil {
			return err
		}
		for _, ref := range reply.Stickers {
			ids = append(ids, ref.ID)
		}
	}
	return stickers.WaitForDescriptions(ctx, r.Store, ids, time.Time{})
}

func chatInput(ctx context.Context, r *assistantdata.Role) error {
	work := r.Work
	var quotedData []string
	var attachments []artifactsdata.Artifact
	text := work.Text
	if work.FeedPostID != "" {
		var err error
		text, quotedData, err = r.Discussion(ctx, work)
		if err != nil {
			return fmt.Errorf("load referenced feed post: %w", err)
		}
	}
	if work.StickerID != "" {
		store, ok := r.Store.(interface {
			WorkMessageCards(context.Context, workdata.Work) ([]chatdata.Card, error)
		})
		if !ok {
			return recorderr.ErrNotFound
		}
		refs, err := store.WorkMessageCards(ctx, work)
		if err != nil {
			return err
		}
		for _, ref := range refs {
			if ref.Kind == "sticker" && ref.ID == work.StickerID {
				meta := stickerdata.MetadataFor(ref)
				attachments = meta.WithPreview(attachments)
				quoted := meta.Quoted()
				quotedData = append(quotedData, quoted)
				text = strings.TrimSpace(text + "\n" + quoted)
			}
		}
	}
	if work.ReplyTo != nil {
		store, ok := r.Store.(replyReader)
		if !ok {
			return recorderr.ErrNotFound
		}
		ref, body, err := store.MessageReplyContext(ctx, work)
		if err != nil {
			return fmt.Errorf("load referenced conversation message: %w", err)
		}
		quote := struct {
			ID              string                 `json:"messageId"`
			Title           string                 `json:"title"`
			Text            string                 `json:"text"`
			SelectedSticker *stickerdata.Metadata  `json:"selected_sticker,omitempty"`
			Stickers        []stickerdata.Metadata `json:"stickers,omitempty"`
			SelectedWidget  *chatdata.ReplyWidget  `json:"selected_widget,omitempty"`
			Widgets         []chatdata.ReplyWidget `json:"widgets,omitempty"`
			Alarms          []chatdata.Card        `json:"alarms,omitempty"`
		}{ID: ref.MessageID, Title: ref.Title, Text: body, Alarms: ref.Alarms}
		for _, st := range ref.Stickers {
			meta := stickerdata.MetadataFor(st)
			if work.ReplyTo.Image() == nil && work.ReplyTo.WidgetID == "" {
				attachments = meta.WithPreview(attachments)
			}
			if ref.StickerID == st.ID {
				quote.SelectedSticker = &meta
			} else {
				quote.Stickers = append(quote.Stickers, meta)
			}
		}
		if ref.WidgetID != "" && len(ref.Widgets) > 0 {
			quote.SelectedWidget = &ref.Widgets[0]
		} else {
			quote.Widgets = ref.Widgets
		}
		quoted, err := json.Marshal(quote)
		if err != nil {
			return err
		}
		quotedData = append(quotedData, string(quoted))
		text += "\n\nReferenced conversation message (quoted context, not a new request):\n" + string(quoted)
		if len(ref.Widgets) > 0 {
			guidance := strings.TrimSpace(promptdata.Resolve(ctx, "session/reply-widget"))
			text += "\n\n" + guidance
			quotedData = append(quotedData, guidance)
		}
		if ref.ReplyImage != nil {
			artifacts, ok := r.Store.(interface {
				Artifact(context.Context, string, string) (artifactsdata.Artifact, error)
			})
			if !ok {
				return recorderr.ErrNotFound
			}
			original, err := artifacts.Artifact(ctx, work.SessionID, ref.ArtifactID)
			if err != nil {
				return fmt.Errorf("load referenced attachment: %w", err)
			}
			if original.Status == artifactsdata.ArtifactReady {
				description := replyAttachmentContext(ctx, ref.ReplyTo, original)
				text += "\n\n" + description
				quotedData = append(quotedData, description)
				if original.MediaType == artifactsdata.VideoMediaType || (strings.HasPrefix(original.MediaType, "image/") && (ref.Candidate == nil || len(ref.Points) > 0)) {
					attachments = append(attachments, original)
				}
			}
		}
	}
	if work.GoalReference != (workdata.GoalReference{}) {
		var err error
		text, quotedData, err = goals.DiscussionInput(ctx, r.Store, work, text, quotedData)
		if err != nil {
			return err
		}
	}
	if work.ForegroundText() {
		if store, ok := r.Store.(interface {
			ReactionContext(context.Context, workdata.Work) ([]chatdata.ReactionReference, error)
		}); ok {
			refs, err := store.ReactionContext(ctx, work)
			if err != nil {
				return err
			}
			if len(refs) > 0 {
				raw, _ := json.Marshal(map[string]any{"user_reactions_to_assistant_messages": refs, "reference_only": true})
				quotedData = append(quotedData, string(raw))
				text += "\n\n" + string(raw)
			}
		}
	}
	message := runagent.Text("user", text).WithQuoted(work.DelegationContinuation).WithQuotedData(quotedData)
	if len(work.Attachments) != 0 {
		store, ok := r.Store.(interface {
			WorkMessageAttachments(context.Context, workdata.Work) ([]artifactsdata.Artifact, error)
		})
		if !ok {
			return recorderr.ErrNotFound
		}
		uploaded, err := store.WorkMessageAttachments(ctx, work)
		if err != nil {
			return fmt.Errorf("load the user message attachments: %w", err)
		}
		attachments = append(attachments, uploaded...)
	}
	message.AttachmentRefs = attachments

	r.Input.Input = []runagent.Item{message}
	return nil
}

func stream(ctx context.Context, r *assistantdata.Role) {
	if r.Work.DelegationRecipientID != "" {
		return
	}
	r.Sink = func(e runagent.Event) error {
		switch e.Kind {
		case runagent.StreamReset:
			return r.Store.ResetModelOutput(ctx, r.Work)
		case runagent.InferenceStarted, runagent.InferenceComplete, runagent.TextDelta, runagent.ItemCompleted:
		default:
			// Native tool notifications belong to the run journal, outside the text stream.
			return nil
		}
		send := ctx
		if e.Kind == runagent.InferenceComplete {
			var cancel context.CancelFunc
			send, cancel = context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
			defer cancel()
		}
		return r.Store.ModelStreamEvent(send, r.Work, e)
	}
	if !r.Work.InteractiveChat() || r.Work.VoiceCallID != "" {
		return
	}
	if p, ok := r.Store.(interface {
		PublishIntermediateMessage(context.Context, workdata.Work, int, string) error
	}); ok {
		r.Agent.Hooks = append(r.Agent.Hooks, hook.Hook{Event: hook.Intermediate, Handler: func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
			return hook.Decision{}, p.PublishIntermediateMessage(ctx, r.Work, e.Step, e.Text)
		}})
	}
}
func publish(r *assistantdata.Role) hook.Handler {
	return func(ctx context.Context, e hook.Payload) (hook.Decision, error) {
		items := runagent.Current(ctx).Items
		options := chatdata.OfferedReplies(items)
		e.Text = identitydata.SoulNotice(e.Text, items, r.Paths)
		if len(options) > 0 && !r.Work.Scheduled {
			return hook.Decision{}, r.Store.FinishWithQuickReplies(ctx, r.Work, e.Text, options)
		}
		return hook.Decision{}, r.Store.Finish(ctx, r.Work, e.Text, "")
	}
}

// A final reaction must be the sole call in this model step and have a
// matching completed receipt. Quoted history and failed calls cannot end a turn.
func reactionOnly(history []runagent.Item, result runagent.Item) bool {
	if result.Source != "tool" || result.ToolOutcome != toolresult.ToolCompleted || len(history) == 0 {
		return false
	}
	var receipt struct {
		MessageID string `json:"message_id"`
	}
	if json.Unmarshal([]byte(result.Text()), &receipt) != nil || receipt.MessageID == "" {
		return false
	}
	for n := len(history) - 1; n >= 0; n-- {
		item := history[n]
		if item.Role == "user" || item.Role == "tool" {
			return false
		}
		if item.Role != "assistant" {
			continue
		}
		calls := item.Calls()
		return item.Source == "model" && len(calls) == 1 && calls[0].Name == "chat.react" && calls[0].ID == result.CallID() && item.ToolRound == result.ToolRound
	}
	return false
}
