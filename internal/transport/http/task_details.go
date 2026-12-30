package http

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/http"
	"strconv"
	"strings"

	schedulesdata "github.com/dearsprout/sprout/internal/features/schedules/contract"
)

type taskDetailStore interface {
	Task(context.Context, string, string) (schedulesdata.Task, error)
	TaskRuns(context.Context, string, string, string, int) ([]schedulesdata.TaskRun, error)
	SetTaskPaused(context.Context, string, string, bool) (schedulesdata.Task, error)
}

type taskArchiveStore interface {
	taskDetailStore
	ArchiveTask(context.Context, string, string) error
}

type taskRunStore interface {
	RunTask(context.Context, string, string, string) error
}

func (a *taskRoutes) registerTaskDetails(mux *http.ServeMux) {
	store, ok := a.store.(taskDetailStore)
	if !ok {
		return
	}
	if runner, ok := a.store.(taskRunStore); ok {
		mux.HandleFunc("POST /api/v1/tasks/{id}/run", func(w http.ResponseWriter, r *http.Request) {
			session, id := r.URL.Query().Get("sessionId"), r.PathValue("id")
			if !validID(w, session) || !validID(w, id) {
				return
			}
			var input struct {
				Key string `json:"key"`
			}
			if r.ContentLength != 0 && !readJSON(w, r, &input) {
				return
			}
			if len(input.Key) > 128 {
				writeError(w, http.StatusBadRequest, "task run key exceeds 128 bytes")
				return
			}
			// 提醒共用全库运行 ID。按任务隔离客户端键，避免与工具调用的幂等键冲突。
			key := input.Key
			if key != "" {
				key = fmt.Sprintf("http-%x", sha256.Sum256([]byte(id+"\x00"+key)))
			}
			if err := runner.RunTask(r.Context(), session, id, key); err != nil {
				a.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusAccepted, struct {
				Queued bool `json:"queued"`
			}{true})
		})
	}
	if archive, ok := a.store.(taskArchiveStore); ok {
		mux.HandleFunc("DELETE /api/v1/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
			session, id := r.URL.Query().Get("sessionId"), r.PathValue("id")
			if !validID(w, session) || !validID(w, id) {
				return
			}
			if err := archive.ArchiveTask(r.Context(), session, id); err != nil {
				a.fail(w, r, err)
				return
			}
			w.WriteHeader(http.StatusNoContent)
		})
	}
	mux.HandleFunc("GET /api/v1/tasks/{id}", func(w http.ResponseWriter, r *http.Request) {
		a.getTaskDetail(store, w, r)
	})
	mux.HandleFunc("GET /api/v1/tasks/{id}/runs", func(w http.ResponseWriter, r *http.Request) {
		query := r.URL.Query()
		session, id := query.Get("sessionId"), r.PathValue("id")
		if !validID(w, session) || !validID(w, id) {
			return
		}
		var before string
		raw, limit := query.Get("cursor"), schedulesdata.TaskRunPageSize
		if raw != "" && (!parseCursor(raw, &before) || before == "") || len(before) > 512 || strings.IndexByte(before, 0) >= 0 {
			writeError(w, http.StatusBadRequest, "invalid_cursor")
			return
		}
		if raw := query.Get("limit"); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 || n > schedulesdata.TaskRunPageSize {
				writeError(w, http.StatusBadRequest, "invalid task run limit")
				return
			}
			limit = n
		}
		runs, err := store.TaskRuns(r.Context(), session, id, before, limit)
		if err != nil {
			a.fail(w, r, err)
			return
		}
		var next string
		if len(runs) > limit {
			runs = runs[:limit]
			next = pageCursor(runs[len(runs)-1].ID)
		}
		writeJSON(w, http.StatusOK, struct {
			Runs       []schedulesdata.TaskRun `json:"runs"`
			NextCursor string                  `json:"nextCursor,omitempty"`
		}{nonnil(runs), next})
	})
	for _, operation := range []string{"pause", "resume"} {
		mux.HandleFunc("POST /api/v1/tasks/{id}/"+operation, func(w http.ResponseWriter, r *http.Request) {
			session, id := r.URL.Query().Get("sessionId"), r.PathValue("id")
			if !validID(w, session) || !validID(w, id) {
				return
			}
			task, err := store.SetTaskPaused(r.Context(), session, id, operation == "pause")
			if err != nil {
				a.fail(w, r, err)
				return
			}
			writeJSON(w, http.StatusOK, Task(task))
		})
	}
}

func (a *taskRoutes) getTaskDetail(store taskDetailStore, w http.ResponseWriter, r *http.Request) {
	session, id := r.URL.Query().Get("sessionId"), r.PathValue("id")
	if !validID(w, session) || !validID(w, id) {
		return
	}
	task, err := store.Task(r.Context(), session, id)
	if err != nil {
		a.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, Task(task))
}
