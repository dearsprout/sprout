package http

import (
	"context"
	"net/http"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/identity"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	workspacefs "github.com/dearsprout/sprout/internal/features/workspace/api"
)

type conversationPort interface {
	ChooseQuickReply(context.Context, string, string, string, string, workdata.ModelRequest) (workdata.Work, error)
	CreateSession(context.Context, chatdata.SessionInput) (chatdata.Session, error)
	Events(context.Context, string, int64, int) ([]chatdata.Event, error)
	FeedPostIconNames(context.Context, []string) (map[string]string, error)
	IdeaIconNames(context.Context, []string) (map[string]string, error)
	Messages(context.Context, string, int) ([]chatdata.Message, error)
	MessagesAround(context.Context, string, string, int) ([]chatdata.Message, error)
	SessionEventCursor(context.Context, string) (int64, error)
	Sessions(context.Context, chatdata.SessionKind) ([]chatdata.Session, error)
	AppIconNames(context.Context, []string) (map[string]string, error)
	AppPages(context.Context, []string) (map[string]string, error)
	Submit(context.Context, workdata.Submission) (workdata.Work, error)
}

type conversationRoutes struct {
	*httpCore
	store               conversationPort
	identity            identity.DocumentService
	messageInstallation func(w http.ResponseWriter, r *http.Request) (string, bool)
	modelRequest        func(requested string) workdata.ModelRequest
	workspaceFS         workspacefs.Service
}

func (a *conversationRoutes) register(mux *http.ServeMux) {
	a.registerWidgets(mux)
	mux.HandleFunc("GET /api/v1/icons/{name}", func(w http.ResponseWriter, r *http.Request) {
		a.serveIcon(w, r, r.PathValue("name"))
	})
	mux.HandleFunc("GET /api/v1/apps/{id}/_icon", a.appIcon)
	mux.HandleFunc("GET /api/v1/sessions", a.sessions)
	mux.HandleFunc("POST /api/v1/sessions", a.createSession)
	a.registerPrimarySession(mux)
	a.registerOnboarding(mux)
	a.registerSessionLifecycle(mux)
	mux.HandleFunc("GET /api/v1/sessions/{id}/messages", a.messages)
	mux.HandleFunc("POST /api/v1/sessions/{id}/messages", a.submit)
	mux.HandleFunc("POST /api/v1/sessions/{id}/messages/{message}/quick-replies", a.chooseQuickReply)
	a.registerMessageActions(mux)
	mux.HandleFunc("GET /api/v1/sessions/{id}/events", a.events)
}
