package chat

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/transaction"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	deliverydata "github.com/dearsprout/sprout/internal/features/delivery/contract"
	onboardingdata "github.com/dearsprout/sprout/internal/features/onboarding/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type onboardingReader interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
}

func readOnboarding(ctx context.Context, db onboardingReader) (onboardingdata.Onboarding, error) {
	var o onboardingdata.Onboarding
	o.Execution = "main_session"
	err := db.QueryRowContext(ctx, `SELECT o.session_id,o.status,o.variant,o.locale,o.time_zone,o.revision,
 COALESCE(o.work_id,''),COALESCE(w.status,'') FROM onboarding_state o
 LEFT JOIN active_work_items w ON w.work_id=o.work_id WHERE o.singleton`).Scan(
		&o.SessionID, &o.Phase, &o.Variant, &o.Locale, &o.TimeZone, &o.Revision, &o.WorkID, &o.WorkState)
	if !errors.Is(err, sql.ErrNoRows) {
		if o.Phase == "existing" {
			o.Reason = "existing_conversation"
		}
		return o, err
	}
	err = db.QueryRowContext(ctx, `SELECT session_id FROM active_session_settings WHERE is_primary`).Scan(&o.SessionID)
	if err != nil {
		return o, transaction.Missing(err)
	}
	var existing bool
	err = db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_messages WHERE role IN ('user','assistant'))`).Scan(&existing)
	o.Phase, o.Variant, o.Locale, o.TimeZone = "not_started", "conversational", "zh-CN", "UTC"
	if existing {
		o.Phase, o.Reason = "existing", "existing_conversation"
	}
	return o, err
}

func (s *ChatStore) Onboarding(ctx context.Context) (onboardingdata.Onboarding, error) {
	return readOnboarding(ctx, s.Pool)
}

func validOnboardingInput(in onboardingdata.OnboardingInput) bool {
	if in.Variant != "" && in.Variant != "conversational" && in.Variant != "ui_driven" {
		return false
	}
	if len(in.Locale) > 35 || !utf8.ValidString(in.Locale) {
		return false
	}
	for _, r := range in.Locale {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-') {
			return false
		}
	}
	if in.TimeZone != "" {
		if _, err := time.LoadLocation(in.TimeZone); err != nil {
			return false
		}
	}
	return len(in.TimeZone) <= 100
}

// ChangeOnboarding serializes the claim and queue write in one transaction.
// Ordinary reconnects never retry failed work or overwrite established settings.
func (s *ChatStore) ChangeOnboarding(ctx context.Context, action string, in onboardingdata.OnboardingInput, model workdata.ModelRequest, nameKnown bool) (onboardingdata.Onboarding, error) {
	if !validOnboardingInput(in) {
		return onboardingdata.Onboarding{}, recorderr.ErrInvalid
	}
	var out onboardingdata.Onboarding
	err := s.Write(ctx, func(tx *common.Tx) error {
		o, err := readOnboarding(ctx, tx)
		if err != nil {
			return err
		}
		if o.Phase == "existing" {
			// An existing conversation must not receive a new-user introduction.
			// Persist the exclusion before any model work is queued.
			_, err = tx.ExecContext(ctx, `INSERT INTO onboarding_state(session_id,status,variant,locale,time_zone)
 VALUES(?1,'existing',?2,?3,?4) ON CONFLICT DO NOTHING`, o.SessionID, o.Variant, o.Locale, o.TimeZone)
			if err != nil {
				return err
			}
			out, err = readOnboarding(ctx, tx)
			return err
		}
		if o.Phase == "not_started" {
			if action != "start" {
				return recorderr.ErrConflict
			}
			if in.Variant != "" {
				o.Variant = in.Variant
			}
			if in.Locale != "" {
				o.Locale = in.Locale
			}
			if in.TimeZone != "" {
				o.TimeZone = in.TimeZone
			}
			if _, err = tx.ExecContext(ctx, `INSERT INTO onboarding_state(session_id,status,variant,locale,time_zone) VALUES(?1,'setup',?2,?3,?4)`, o.SessionID, o.Variant, o.Locale, o.TimeZone); err != nil {
				return err
			}
			o.Phase = "setup"
		}
		if o.Phase == "setup" {
			var alreadyTalking bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM active_messages WHERE role IN ('user','assistant'))`).Scan(&alreadyTalking); err != nil {
				return err
			}
			if alreadyTalking {
				if _, err = tx.ExecContext(ctx, `UPDATE onboarding_state SET status='existing',revision=revision+1,updated_at=utc_now() WHERE singleton`); err != nil {
					return err
				}
				out, err = readOnboarding(ctx, tx)
				return err
			}
		}
		var welcome bool
		switch action {
		case "start":
			welcome = o.Phase == "setup" && o.Variant == "conversational"
		case "retry":
			if in.WorkID == "" {
				return recorderr.ErrInvalid
			}
			welcome = o.Phase == "welcome_pending" && o.WorkID == in.WorkID && (o.WorkState == "failed" || o.WorkState == "cancelled")
		default:
			return recorderr.ErrInvalid
		}
		if welcome {
			turn := onboardingdata.OnboardingTurn{Locale: o.Locale, TimeZone: o.TimeZone, NameKnown: nameKnown}
			body, _ := json.Marshal(turn)
			var work workdata.Work
			if err := transaction.Submit(ctx, tx, workdata.Submission{ID: recorderr.NewID(), SessionID: o.SessionID, Kind: workdata.KindChat, Text: string(body), ModelRequest: &model, OnboardingPhase: "welcome"}, &work); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE onboarding_state SET status='welcome_pending',work_id=?1,revision=revision+1,updated_at=utc_now() WHERE singleton`, work.ID); err != nil {
				return err
			}
		}
		out, err = readOnboarding(ctx, tx)
		return err
	})
	return out, err
}

// Called after the explicitly chosen identity is saved. A child cannot advance
// the root conversation's onboarding, even if it knows the same session ID.
func (s *ChatStore) OnboardingNamed(ctx context.Context, work workdata.Work) error {
	if !work.InteractiveChat() {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		if _, err := transaction.AssertLease(ctx, tx, work); err != nil {
			return err
		}
		return transaction.CompleteOnboarding(ctx, tx, work.SessionID)
	})
}

// RecoverOnboarding reconciles work with the durable conversation before
// workers start. A completed welcome cannot have another active opening turn.
func (s *ChatStore) RecoverOnboarding(ctx context.Context) error {
	return s.Write(ctx, func(tx *common.Tx) error {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT o.work_id FROM onboarding_state o
  JOIN active_work_items w ON w.work_id=o.work_id AND w.session_id=o.session_id
  WHERE o.status='completed' AND w.metadata_json->>'onboardingPhase'<>'welcome'`).Scan(&id)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if id != "" {
			if err := transaction.CancelWork(ctx, tx, id); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE onboarding_state SET work_id=NULL,revision=revision+1,updated_at=utc_now() WHERE work_id=?`, id); err != nil {
				return err
			}
		}
		_, err = tx.ExecContext(ctx, `UPDATE onboarding_state AS o SET status='completed',revision=revision+1,updated_at=utc_now()
  WHERE status='awaiting_name' AND EXISTS (SELECT 1 FROM active_work_items w JOIN work_executions x USING(work_id)
   WHERE w.session_id=o.session_id AND w.kind='chat' AND w.status='completed' AND x.input_message_id IS NOT NULL)`)
		return err
	})
}

func (s *ChatStore) OnboardingGuidance(ctx context.Context, work workdata.Work) (string, error) {
	if !work.InteractiveChat() || work.ConnectorContinuation != "" {
		return "", nil
	}
	var active bool
	err := s.Pool.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM onboarding_state WHERE session_id=?1 AND status='awaiting_name')`, work.SessionID).Scan(&active)
	if err != nil || !active {
		return "", err
	}
	return s.Rules.Prompts.Resolve(ctx, "session/onboarding-guidance"), nil
}

// QueueOnboardingTour is an internal product-message entry point. There is no
// public endpoint accepting lesson copy, and no automatic seven-day campaign.
// A caller must supply a reviewed, actually supported lesson and stable ID.
func (s *ChatStore) QueueOnboardingTour(ctx context.Context, lessonID, copy string, mainModel workdata.ModelRequest) (workdata.Work, error) {
	if strings.TrimSpace(lessonID) == "" || len(lessonID) > 100 || !utf8.ValidString(lessonID) || strings.ContainsRune(lessonID, 0) || strings.TrimSpace(copy) == "" || len(copy) > 8000 || !utf8.ValidString(copy) || strings.ContainsRune(copy, 0) {
		return workdata.Work{}, recorderr.ErrInvalid
	}
	var out workdata.Work
	err := s.Write(ctx, func(tx *common.Tx) error {
		var id string
		err := tx.QueryRowContext(ctx, `SELECT prepare_work_id FROM onboarding_handoffs WHERE lesson_id=?1`, lessonID).Scan(&id)
		if err == nil {
			out, err = transaction.ResumeWork(ctx, tx, tx.QueryRowContext(ctx, transaction.WorkSelect+" WHERE w.work_id=?1", id))
			if err != nil {
				return err
			}
			var turn onboardingdata.OnboardingTurn
			if err := json.Unmarshal([]byte(out.Text), &turn); err != nil {
				return err
			}
			if turn.Copy != copy {
				return recorderr.ErrConflict
			}
			return err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		o, err := readOnboarding(ctx, tx)
		if err != nil {
			return err
		}
		if o.Phase != "completed" {
			return recorderr.ErrConflict
		}
		body, _ := json.Marshal(onboardingdata.OnboardingTurn{Locale: o.Locale, TimeZone: o.TimeZone, Copy: copy})
		// This worker transports prepared product copy and makes no inference.
		// Its model field freezes the later root delivery model at admission.
		if err := transaction.Submit(ctx, tx, workdata.Submission{ID: recorderr.NewID(), SessionID: o.SessionID, Kind: onboardingdata.OnboardingTourWorkKind, Text: string(body), ModelRequest: &mainModel, OnboardingPhase: "tour_prepare"}, &out); err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `INSERT INTO onboarding_handoffs(lesson_id,session_id,prepare_work_id) VALUES(?1,?2,?3)`, lessonID, o.SessionID, out.ID)
		return err
	})
	return out, err
}

func (s *ChatStore) HandoffOnboardingTour(ctx context.Context, work workdata.Work) error {
	if work.Kind != onboardingdata.OnboardingTourWorkKind || work.OnboardingPhase != "tour_prepare" {
		return recorderr.ErrInvalid
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, work)
		if err != nil {
			return err
		}
		var delivered *string
		if err = tx.QueryRowContext(ctx, `SELECT delivery_work_id FROM onboarding_handoffs WHERE prepare_work_id=?1 AND session_id=?2`, work.ID, work.SessionID).Scan(&delivered); err != nil {
			return transaction.Missing(err)
		}
		if delivered == nil {
			var turn onboardingdata.OnboardingTurn
			if err := json.Unmarshal([]byte(work.Text), &turn); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `SELECT COALESCE(max(m.event_seq),0) FROM active_messages m
 JOIN active_session_events se USING(event_seq) WHERE se.session_id=?1 AND m.role='user'`, work.SessionID).Scan(&turn.UserCursor); err != nil {
				return err
			}
			body, _ := json.Marshal(turn)
			var root workdata.Work
			if err := transaction.Submit(ctx, tx, workdata.Submission{ID: recorderr.NewID(), SessionID: work.SessionID, Kind: workdata.KindChat, Text: string(body), ParentID: work.ID, Model: work.Model, OnboardingPhase: "tour_delivery"}, &root); err != nil {
				return err
			}
			if _, err = tx.ExecContext(ctx, `UPDATE onboarding_handoffs SET delivery_work_id=?2 WHERE prepare_work_id=?1`, work.ID, root.ID); err != nil {
				return err
			}
		}
		return transaction.Terminalize(ctx, tx, work.ID, agent, "completed", "handed to main session", "")
	})
}

func (s *ChatStore) FinishOnboarding(ctx context.Context, work workdata.Work, messages []string, options []chatdata.QuickReplyOption) error {
	if work.Kind != workdata.KindChat || (work.OnboardingPhase != "welcome" && work.OnboardingPhase != "tour_delivery") {
		return recorderr.ErrInvalid
	}
	if len(messages) == 0 && work.OnboardingPhase != "tour_delivery" {
		return recorderr.ErrInvalid
	}
	if len(messages) > 4 {
		return recorderr.ErrInvalid
	}
	for _, message := range messages {
		if strings.TrimSpace(message) == "" || len(message) > 4000 || !utf8.ValidString(message) || strings.ContainsRune(message, 0) {
			return recorderr.ErrInvalid
		}
	}
	return s.Write(ctx, func(tx *common.Tx) error {
		agent, err := transaction.AssertLease(ctx, tx, work)
		if err != nil {
			return err
		}
		if agent != "root:"+work.SessionID {
			return recorderr.ErrInvalid
		}
		if work.OnboardingPhase == "tour_delivery" {
			var owned bool
			if err = tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM onboarding_handoffs WHERE delivery_work_id=?1 AND session_id=?2)`, work.ID, work.SessionID).Scan(&owned); err != nil {
				return err
			}
			if !owned {
				return recorderr.ErrInvalid
			}
			if len(messages) > 0 {
				// Main-agent wording enters the normal quiet-hours outbox. Pending
				// is not delivered, and expired educational copy is never revived.
				now := time.Now()
				expires := now.Add(deliverydata.OnboardingDeadline)
				last := len(messages) - 1
				item := deliverydata.Delivery{SessionID: work.SessionID, Text: messages[last], EarlierMessages: messages[:last], ExpiresAt: &expires}
				if len(options) > 0 {
					item.QuickReplies = &chatdata.QuickReplies{Options: options}
				}
				if err = transaction.Enqueue(ctx, tx, "onboarding:"+work.ID, "", work.ID, item, "pending", now); err != nil {
					return err
				}
			}
		} else {
			o, err := readOnboarding(ctx, tx)
			if err != nil {
				return err
			}
			if o.WorkID != work.ID || o.SessionID != work.SessionID {
				return recorderr.ErrConflict
			}
			for i, message := range messages {
				var replies []chatdata.QuickReplyOption
				if i == len(messages)-1 {
					replies = options
				}
				if err = transaction.FinishMessage(ctx, tx, work, message, replies); err != nil {
					return err
				}
			}
			var turn onboardingdata.OnboardingTurn
			if err = json.Unmarshal([]byte(work.Text), &turn); err != nil {
				return err
			}
			phase := "completed"
			if !turn.NameKnown {
				phase = "awaiting_name"
			}
			if _, err = tx.ExecContext(ctx, `UPDATE onboarding_state SET status=?1,revision=revision+1,updated_at=utc_now() WHERE singleton`, phase); err != nil {
				return err
			}
		}
		if err = transaction.Terminalize(ctx, tx, work.ID, agent, "completed", strings.Join(messages, "\n\n"), ""); err != nil {
			return err
		}
		return transaction.AppendEvent(ctx, tx, work.SessionID, work.ID, "work.completed", "", "", nil)
	})
}
