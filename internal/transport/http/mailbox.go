package http

import (
	"errors"
	"net/http"
	"strconv"

	mb "github.com/dearsprout/sprout/internal/features/mailbox/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func mailboxError(w http.ResponseWriter, err error) {
	// Only fixed, local messages may cross this boundary.
	switch err {
	case mb.ErrSenderName, mb.ErrSignupInput, mb.ErrSignupTaken, mb.ErrSignupDomain, mb.ErrSignupRejected, mb.ErrSignupKey,
		mb.ErrOTPFormat, mb.ErrOTPInvalid, mb.ErrOTPExpired, mb.ErrOTPLimit:
		writeError(w, 400, err.Error())
		return
	case mb.ErrRateLimit:
		writeError(w, 429, err.Error())
		return
	case mb.ErrSignupUnknown, mb.ErrSignupUnavailable:
		writeError(w, 502, err.Error())
		return
	}
	switch {
	case errors.Is(err, mb.ErrLogin):
		writeError(w, 400, mb.ErrLogin.Error())
	case errors.Is(err, mb.ErrConfig), errors.Is(err, record.ErrInvalid):
		writeError(w, 400, mb.ErrConfig.Error())
	case errors.Is(err, record.ErrNotFound):
		writeError(w, 404, "未找到邮箱或邮件往来")
	case errors.Is(err, record.ErrConflict), errors.Is(err, mb.ErrStale):
		writeError(w, 409, mb.ErrStale.Error())
	case errors.Is(err, mb.ErrNetwork):
		writeError(w, 502, mb.ErrNetwork.Error())
	case errors.Is(err, mb.ErrUnknown):
		writeError(w, 502, mb.ErrUnknown.Error())
	default:
		writeError(w, 500, "邮箱操作未完成")
	}
}
func registerMailbox(mux *http.ServeMux, s mb.API) {
	if s == nil {
		return
	}
	mux.HandleFunc("GET /api/v1/assistant/mailbox", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		v, err := s.Status(r.Context())
		if err != nil {
			mailboxError(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("POST /api/v1/assistant/mailbox", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var in mb.MailboxBind
		if !readStrictJSON(w, r, &in) {
			return
		}
		v, err := s.Bind(r.Context(), in)
		if err != nil {
			mailboxError(w, err)
			return
		}
		writeJSON(w, 201, v)
	})
	mux.HandleFunc("PATCH /api/v1/assistant/mailbox", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var in mb.MailboxPatch
		if !readStrictJSON(w, r, &in) {
			return
		}
		v, err := s.Update(r.Context(), in)
		if err != nil {
			mailboxError(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("DELETE /api/v1/assistant/mailbox", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Unbind(r.Context()); err != nil {
			mailboxError(w, err)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/v1/assistant/mailbox/signup", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var in mb.MailboxSignup
		if !readStrictJSON(w, r, &in) {
			return
		}
		v, err := s.Signup(r.Context(), in)
		if err != nil {
			mailboxError(w, err)
			return
		}
		writeJSON(w, 201, v)
	})
	mux.HandleFunc("POST /api/v1/assistant/mailbox/signup/verify", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		var in mb.MailboxVerify
		if !readStrictJSON(w, r, &in) {
			return
		}
		v, err := s.VerifySignup(r.Context(), in)
		if err != nil {
			mailboxError(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("POST /api/v1/assistant/mailbox/signup/resend", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		v, err := s.ResendSignup(r.Context())
		if err != nil {
			mailboxError(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("DELETE /api/v1/assistant/mailbox/signup", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		if err := s.CancelSignup(r.Context()); err != nil {
			mailboxError(w, err)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("GET /api/v1/assistant/mailbox/threads", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		limit := 30
		if raw := r.URL.Query().Get("limit"); raw != "" {
			limit, _ = strconv.Atoi(raw)
		}
		v, err := s.Threads(r.Context(), r.URL.Query().Get("cursor"), limit)
		if err != nil {
			mailboxError(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("GET /api/v1/assistant/mailbox/threads/{threadId}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		v, err := s.Thread(r.Context(), r.PathValue("threadId"))
		if err != nil {
			mailboxError(w, err)
			return
		}
		writeJSON(w, 200, v)
	})
	mux.HandleFunc("POST /api/v1/assistant/mailbox/threads/{threadId}/messages/{messageId}/retry", func(w http.ResponseWriter, r *http.Request) {
		if err := s.Retry(r.Context(), r.PathValue("threadId"), r.PathValue("messageId")); err != nil {
			mailboxError(w, err)
			return
		}
		w.WriteHeader(204)
	})
	mux.HandleFunc("POST /api/v1/assistant/mailbox/threads/{threadId}/approvals/{approvalId}/decision", func(w http.ResponseWriter, r *http.Request) {
		var in mb.MailboxDecision
		if !readStrictJSON(w, r, &in) {
			return
		}
		if err := s.Decide(r.Context(), r.PathValue("threadId"), r.PathValue("approvalId"), in); err != nil {
			mailboxError(w, err)
			return
		}
		w.WriteHeader(204)
	})
}
