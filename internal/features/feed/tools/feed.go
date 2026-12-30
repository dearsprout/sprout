package tools

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/dearsprout/sprout/internal/features/feed"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	assistantdata "github.com/dearsprout/sprout/internal/features/roles/contract"
	tooldata "github.com/dearsprout/sprout/internal/features/tool/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	rttool "github.com/dearsprout/sprout/internal/runtime/tool"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

type Tools struct {
	*assistantdata.Registration
	Store any
}

const CreateFeedPost = "feed.create_post"

func (r *Tools) RegisterFeed() {
	store, ok := r.Store.(interface {
		SubmitFeedRun(context.Context, feeddata.RunRequest) (feeddata.Run, error)
	})
	if !ok {
		return
	}
	r.Add(CreateFeedPost, "tools/feed-create-post", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 feed.create_post", tooldata.Generic, tooldata.NoActivity)),
		[]rttool.Field{rttool.Required("instruction"), rttool.Optional("source_url"), rttool.Optional("image_artifact_id")},
		func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
			run, err := store.SubmitFeedRun(ctx, feeddata.RunRequest{
				ID: work.EffectID(), SessionID: work.SessionID, Instruction: a.Text("instruction"), Model: work.Model,
				ParentWorkID: work.ID, SourceURL: a.Text("source_url"), ImageArtifactID: a.Text("image_artifact_id"),
			})
			if err != nil {
				return nil, err
			}
			return struct {
				RunID string `json:"runId"`
				State string `json:"state"`
			}{run.ID, run.State}, nil
		})
	r.RegisterFeedManagement()
}

type feedToolStore interface {
	FeedPreferences(context.Context) (feeddata.Preferences, error)
	SetFeedBriefForOperation(context.Context, string, string, feeddata.Mutation) (feeddata.Preferences, error)
	FeedStatus(context.Context, bool) (feeddata.Status, error)
	RegenerateFeed(context.Context, string, []string, string) (feeddata.Run, error)
	FeedSnapshot(context.Context, *feeddata.Cursor, int) (feeddata.Snapshot, error)
	SearchFeed(context.Context, *feeddata.Cursor, int, string) (feeddata.Snapshot, error)
	FeedPost(context.Context, string) (feeddata.Post, error)
	FeedWirePost(context.Context, string) (feeddata.Post, error)
	PatchFeedPost(context.Context, string, feeddata.PatchPost) (feeddata.Post, error)
	DeleteFeedPost(context.Context, string, feeddata.Mutation) error
	ReorderFeed(context.Context, feeddata.OrderRequest) (feeddata.MutationResult, error)
	FeedReading(context.Context, string, int64, int64, int) (feeddata.ReadingPage, error)
	MoveFeedInReading(context.Context, string, feeddata.ReadingMove) (feeddata.MutationResult, error)
}

func (r *Tools) RegisterFeedManagement() {
	store, ok := r.Store.(feedToolStore)
	if !ok {
		return
	}
	revision := rttool.Field{Name: "revision", Kind: "integer", Required: true}

	if schedule, ok := r.Store.(interface {
		FeedSchedule(context.Context) (feeddata.Schedule, error)
		SetFeedScheduleForOperation(context.Context, feeddata.Schedule, string) (feeddata.Schedule, error)
		MutateFeedReaction(context.Context, string, *feeddata.Reaction, feeddata.Mutation) (feeddata.Post, error)
	}); ok {
		r.Add("feed.get_schedule", "tools/feed-get-schedule", tooldata.Use(tooldata.Serial, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 feed.get_schedule", tooldata.Generic, tooldata.NoActivity)), nil, func(ctx context.Context, _ assistantdata.Invocation, _ rttool.Arguments) (any, error) {
			return schedule.FeedSchedule(ctx)
		})
		r.Add("feed.update_schedule", "tools/feed-update-schedule", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 feed.update_schedule", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{revision, rttool.Optional("time"), rttool.Optional("zone"), {Name: "enabled", Kind: "boolean"}, {Name: "notify_edition", Kind: "boolean"}}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			current, err := schedule.FeedSchedule(ctx)
			if err != nil {
				return nil, err
			}
			current.Revision = a.Integer("revision")
			current.UpdatedAt = time.Time{}
			if a.Has("time") {
				current.Time = a.Text("time")
			}
			if a.Has("zone") {
				current.TimeZone = a.Text("zone")
			}
			if a.Has("enabled") {
				current.Enabled = a.Boolean("enabled")
			}
			if a.Has("notify_edition") {
				current.NotifyEdition = a.Boolean("notify_edition")
				current.NotifyEditionSet = true
			}
			// The operation receipt binds the effective requested change and revision.
			return schedule.SetFeedScheduleForOperation(ctx, current, w.EffectID())
		})
		r.Add("feed.react_post", "tools/feed-react-post", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 feed.react_post", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("post_id"), rttool.Required("reaction"), revision}, func(ctx context.Context, w assistantdata.Invocation, a rttool.Arguments) (any, error) {
			var reaction *feeddata.Reaction
			if a.Text("reaction") != "clear" {
				value := feeddata.Reaction(a.Text("reaction"))
				reaction = &value
			}
			return schedule.MutateFeedReaction(ctx, a.Text("post_id"), reaction, feedToolMutation(w, a))
		})
	}
	paging := []rttool.Field{rttool.Optional("before"), {Name: "limit", Kind: "integer"}}
	r.Add("feed.get_status", "tools/feed-get-status", tooldata.Use(tooldata.Serial, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "查看动态发布情况", tooldata.Generic, tooldata.NoActivity)), nil,
		func(ctx context.Context, work assistantdata.Invocation, _ rttool.Arguments) (any, error) {
			return store.FeedStatus(ctx, work.Model != "")
		})
	r.Add("feed.get_prompt", "tools/feed-get-prompt", tooldata.Use(tooldata.Serial, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "读取动态偏好", tooldata.Generic, tooldata.NoActivity)), nil,
		func(ctx context.Context, _ assistantdata.Invocation, _ rttool.Arguments) (any, error) {
			return store.FeedPreferences(ctx)
		})
	r.Add("feed.update_prompt", "tools/feed-update-prompt", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "保存动态偏好", tooldata.Generic, tooldata.NoActivity)),
		[]rttool.Field{rttool.Required("prompt"), revision}, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
			return store.SetFeedBriefForOperation(ctx, a.Text("prompt"), "", feedToolMutation(work, a))
		})
	r.Add("feed.regenerate", "tools/feed-regenerate", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 feed.regenerate", tooldata.Generic, tooldata.NoActivity)), nil,
		func(ctx context.Context, work assistantdata.Invocation, _ rttool.Arguments) (any, error) {
			if work.Model == "" {
				return nil, workdata.ErrModelUnavailable
			}
			return store.RegenerateFeed(ctx, work.EffectID(), []string{work.Model}, "")
		})
	listFields := append(append([]rttool.Field{}, paging...), rttool.Optional("view_id"), rttool.Field{Name: "after", Kind: "integer"})
	r.Add("feed.list_posts", "tools/feed-list-posts", tooldata.Use(tooldata.Serial, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "查看动态列表", tooldata.Generic, tooldata.NoActivity)), listFields,
		func(ctx context.Context, _ assistantdata.Invocation, a rttool.Arguments) (any, error) {
			cursor, limit, err := feedToolPage(a)
			if err != nil {
				return nil, err
			}
			if id := a.Text("view_id"); id != "" {
				if cursor != nil {
					return nil, recorderr.ErrInvalid
				}
				return compactReading(store.FeedReading(ctx, id, a.Integer("after"), 0, limit))
			}
			if a.Has("after") {
				return nil, recorderr.ErrInvalid
			}
			return compactSnapshot(store.FeedSnapshot(ctx, cursor, limit))
		})
	r.Add("feed.search", "tools/feed-search", tooldata.Use(tooldata.Serial, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Search, "搜索动态", tooldata.Generic, tooldata.NoActivity)), append([]rttool.Field{rttool.Required("query")}, paging...),
		func(ctx context.Context, _ assistantdata.Invocation, a rttool.Arguments) (any, error) {
			cursor, limit, err := feedToolPage(a)
			if err != nil {
				return nil, err
			}
			return compactSnapshot(store.SearchFeed(ctx, cursor, limit, a.Text("query")))
		})
	r.Add("feed.get_post", "tools/feed-get-post", tooldata.Use(tooldata.Serial, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "阅读动态", tooldata.Generic, tooldata.NoActivity)), []rttool.Field{rttool.Required("post_id")},
		func(ctx context.Context, _ assistantdata.Invocation, a rttool.Arguments) (any, error) {
			id := a.Text("post_id")
			if !feeddata.ValidID(id) {
				return nil, recorderr.ErrInvalid
			}
			post, err := store.FeedPost(ctx, id)
			if errors.Is(err, recorderr.ErrNotFound) {
				return store.FeedWirePost(ctx, id)
			}
			return post, err
		})
	r.Add("feed.update_post", "tools/feed-update-post", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 feed.update_post", tooldata.Generic, tooldata.NoActivity)),
		[]rttool.Field{rttool.Required("post_id"), revision, rttool.Optional("title"), rttool.Optional("body")}, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
			patch := feeddata.PatchPost{Mutation: feedToolMutation(work, a)}
			if a.Has("title") {
				value := a.Text("title")
				patch.Title = &value
			}
			if a.Has("body") {
				value := a.Text("body")
				patch.Body = &value
			}
			return store.PatchFeedPost(ctx, a.Text("post_id"), patch)
		})
	r.Add("feed.delete_post", "tools/feed-delete-post", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 feed.delete_post", tooldata.Generic, tooldata.NoActivity)),
		[]rttool.Field{rttool.Required("post_id"), revision}, func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
			id := a.Text("post_id")
			err := store.DeleteFeedPost(ctx, id, feedToolMutation(work, a))
			return map[string]any{"id": id, "deleted": err == nil}, err
		})
	r.Add("feed.reorder_posts", "tools/feed-reorder-posts", tooldata.Use(tooldata.Change, tooldata.Foreground, tooldata.Deferred, tooldata.Standard, tooldata.Show(tooldata.Plain, "使用工具 feed.reorder_posts", tooldata.Generic, tooldata.NoActivity)),
		[]rttool.Field{revision, {Name: "post_ids", Kind: "string_array"}, rttool.Optional("view_id"), rttool.Optional("post_id"), {Name: "position", Kind: "integer"}},
		func(ctx context.Context, work assistantdata.Invocation, a rttool.Arguments) (any, error) {
			if view := a.Text("view_id"); view != "" {
				position := a.Integer("position")
				if a.Has("post_ids") || position < 1 || position > int64(^uint(0)>>1) {
					return nil, recorderr.ErrInvalid
				}
				return store.MoveFeedInReading(ctx, view, feeddata.ReadingMove{
					Mutation: feedToolMutation(work, a), PostID: a.Text("post_id"), Position: int(position),
				})
			}
			var ids []string
			if a.Has("position") || a.Has("post_id") || json.Unmarshal(a["post_ids"], &ids) != nil {
				return nil, recorderr.ErrInvalid
			}
			return store.ReorderFeed(ctx, feeddata.OrderRequest{Mutation: feedToolMutation(work, a), PostIDs: ids})
		})
}

func feedToolMutation(work assistantdata.Invocation, a rttool.Arguments) feeddata.Mutation {
	revision := a.Integer("revision")
	return feeddata.Mutation{ID: work.EffectID(), ExpectedRevision: &revision}
}

func feedToolPage(a rttool.Arguments) (*feeddata.Cursor, int, error) {
	limit := int64(10)
	if a.Has("limit") {
		limit = a.Integer("limit")
	}
	if limit < 1 || limit > feeddata.MaxPage {
		return nil, 0, recorderr.ErrInvalid
	}
	cursor, err := feed.DecodeCursor(a.Text("before"))
	return cursor, int(limit), err
}
