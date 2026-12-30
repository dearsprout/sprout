package contract

import (
	permissions "github.com/dearsprout/sprout/internal/security/review/permission"
)

// A handoff may contain model-written instructions. Only the original user
// message can supply choices or intent, even when resuming after connection.
func (w Work) UsesBoundUserMessage() bool {
	return w.InteractiveChat() && (w.VoiceCallID != "" || w.ConnectorContinuation != "")
}

func (w Work) UserRequest() string {
	if w.ApprovalPurpose != "" || w.UsesBoundUserMessage() {
		return w.ApprovalPurpose
	}
	return w.Text
}

func (w Work) ApprovalSubject() permissions.Subject {
	chat := w.KindPolicy().Chat
	return permissions.Subject{SessionID: w.SessionID, WorkID: w.ID, Purpose: w.UserRequest(), Scheduled: w.Scheduled, Unattended: w.Scheduled || w.Metadata().BackgroundSilent,
		Websites: chat || w.Kind == KindSubagent && w.DelegationRole == DelegationBrowser, Connectors: chat, Exec: w.CanExecuteCommand(), BackgroundExec: w.BackgroundCommand()}
}

// BackgroundCommand is the sole capability decision for user-requested
// background commands. CommandSource is reconstructed from durable ownership.
func (w Work) BackgroundCommand() bool {
	if w.OnboardingPhase != "" || w.DelegationRole != "" || w.DelegationContinuation || w.BackgroundSilent {
		return false
	}
	switch w.CommandSource {
	case "cron", "watcher":
		return w.Kind == KindResearch && w.Scheduled
	case "delegation":
		return w.Kind == KindSubagent && !w.Scheduled && w.DelegationRecipientID != "" && w.CommandCreator != "" && (w.SessionKind == "chat" || w.SessionKind == "side_chat")
	}
	return false
}
func (w Work) CanExecuteCommand() bool { return w.InteractiveChat() || w.BackgroundCommand() }
