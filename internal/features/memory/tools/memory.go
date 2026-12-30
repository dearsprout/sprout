// Package tools declares lookup of conversation history and memory files.
package tools

import (
	"context"
	"strings"

	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	memorydata "github.com/dearsprout/sprout/internal/features/memory/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type documents interface {
	SearchMemory(context.Context, string) ([]memorydata.MemoryHit, error)
	MemoryLine(string) (memorydata.MemoryHit, error)
}

type conversation interface {
	Messages(context.Context, string, int) ([]chatdata.Message, error)
}

func Register(r *assistantdata.Registration, files documents, store conversation) {
	r.Add("memory.search", "tools/memory-search", tooldata.Use(tooldata.Parallel, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Search, "搜索记忆", tooldata.Generic, "searching_memory")), []rttool.Field{rttool.Required("query")}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		history, err := store.Messages(ctx, w.SessionID, 1000)
		if err != nil {
			return nil, err
		}
		matches := make([]chatdata.Message, 0, 20)
		q := strings.ToLower(a.Text("query"))
		for i := len(history) - 1; i >= 0 && len(matches) < 20; i-- {
			m := history[i]
			m.Text = stickerdata.PlainText(m.Text, m.Cards)
			if !m.Deleted && strings.Contains(strings.ToLower(m.Text), q) {
				body := []rune(m.Text)
				m.Text = string(body[:min(len(body), 1000)])
				matches = append(matches, m)
			}
		}
		var hits []memorydata.MemoryHit
		if files != nil {
			hits, err = files.SearchMemory(ctx, q)
			if err != nil {
				return nil, err
			}
		}
		return map[string]any{"files": hits, "messages": matches}, nil
	})
	r.Add("memory.get", "tools/memory-get", tooldata.Use(tooldata.Parallel, tooldata.Shared, tooldata.Interactive, tooldata.Standard, tooldata.Show(tooldata.Read, "读取", tooldata.Generic, "searching_memory")), []rttool.Field{rttool.Required("id")}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
		if files != nil && strings.HasPrefix(a.Text("id"), "file:") {
			return files.MemoryLine(a.Text("id"))
		}
		history, err := store.Messages(ctx, w.SessionID, 1000)
		if err != nil {
			return nil, err
		}
		for _, m := range history {
			if !m.Deleted && m.ID == a.Text("id") {
				m.Text = stickerdata.PlainText(m.Text, m.Cards)
				return m, nil
			}
		}
		return nil, recorderr.ErrNotFound
	})
}
