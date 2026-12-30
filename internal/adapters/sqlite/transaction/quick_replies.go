package transaction

import (
	"context"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"strings"
)

func FinishMessage(ctx context.Context, tx *common.Tx, work workdata.Work, text string, options []chatdata.QuickReplyOption) error {
	if !work.InteractiveChat() {
		text = stickerdata.Strip(text)
	}
	var attachments []artifactsdata.Artifact
	var cards []chatdata.Card
	if work.AvatarOutcome != "" {
		share, err := avatarShare(ctx, tx, work.ID)
		if err != nil || share == nil {
			return err
		}
		cards = []chatdata.Card{*share}
	} else if work.Kind == workdata.KindChat && !work.Scheduled {
		var err error
		attachments, err = attachmentsForWork(ctx, tx, work)
		if err != nil {
			return err
		}
		appRefs, err := AppReferencesForWork(ctx, tx, work)
		if err != nil {
			return err
		}
		taskRefs, err := taskReferencesForWork(ctx, tx, work)
		if err != nil {
			return err
		}
		connect, err := connectorConnectReferences(ctx, tx, work.ID)
		if err != nil {
			return err
		}
		alarms, err := alarmReferences(ctx, tx, work.SessionID, work.ID)
		if err != nil {
			return err
		}
		cards = MergeMessageCards(connect, alarms, appRefs, taskRefs)

		share, err := avatarShare(ctx, tx, work.ID)
		if err != nil {
			return err
		}
		skin, err := skinReference(ctx, tx, work.ID)
		if err != nil {
			return err
		}
		var selections []chatdata.Card
		for _, ref := range []*chatdata.Card{share, skin} {
			if ref != nil {
				selections = append(selections, *ref)
			}
		}
		var inline []chatdata.Card
		text, inline, err = InlineReferences(ctx, tx, work, text, chatdata.MaxMessageCards-len(selections))
		if err != nil {
			return err
		}
		inline = append(inline, selections...)
		// Explicit placements precede automatic suggestions within the four-card budget.
		cards = append(inline, cards[:min(len(cards), chatdata.MaxMessageCards-len(inline))]...)
	}
	var files []artifactsdata.Artifact
	if work.InteractiveChat() || work.DelegationContinuation && work.AvatarOutcome == "" && !work.BackgroundSilent {
		// Candidate sets stay together with their selection prompt.
		choices := attachments[:0]
		for _, item := range attachments {
			if item.Choice != nil {
				choices = append(choices, item)
			} else {
				files = append(files, item)
			}
		}
		attachments = choices
	}
	var notify string
	if strings.TrimSpace(text) != "" || len(options)+len(attachments)+len(cards) > 0 {
		message := chatdata.Message{Role: "assistant", Text: text, Cards: cards, Attachments: attachments}
		if len(options) > 0 {
			message.QuickReplies = &chatdata.QuickReplies{Options: options}
		}
		var err error
		notify, err = appendMessageWithData(ctx, tx, work.SessionID, work.ID, message)
		if err != nil {
			return err
		}
	}
	for _, card := range files {
		if err := AppendArtifactMessage(ctx, tx, work, card); err != nil {
			return err
		}
	}
	if notify == "" {
		// Immediate attachments never enqueue a notification on their own.
		var err error
		notify, _, err = LastArtifactMessage(ctx, tx, work.SessionID, work.ID)
		if err != nil || notify == "" {
			return err
		}
	}
	return NotifyAssistantMessage(ctx, tx, work.SessionID, notify)
}
