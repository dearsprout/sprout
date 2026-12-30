package assistant

import (
	"context"
	"encoding/json"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (*workStore) FeedEditorialPlan(context.Context, workdata.Work) (feeddata.Plan, error) {
	return feeddata.Plan{}, recorderr.ErrNotFound
}
func (*workStore) FeedPreferences(context.Context) (feeddata.Preferences, error) {
	return feeddata.Preferences{}, nil
}
func (*workStore) FeedPost(context.Context, string) (feeddata.Post, error) {
	return feeddata.Post{}, recorderr.ErrNotFound
}
func (*workStore) FeedTaste(context.Context, workdata.Work, int64) (feeddata.TasteSnapshot, error) {
	return feeddata.TasteSnapshot{}, nil
}
func (*workStore) SaveFeedTaste(context.Context, workdata.Work, feeddata.TasteInput, []feeddata.TasteNote) (bool, error) {
	return true, nil
}
func (*workStore) FeedTopicPlan(context.Context, feeddata.TopicPlanKey) ([]feeddata.PublicQuestion, error) {
	return nil, nil
}
func (*workStore) SaveFeedTopicPlan(context.Context, workdata.Work, feeddata.TopicPlan) error {
	return nil
}
func (*workStore) QueueFeedTopicPlan(context.Context, feeddata.TopicPlan, []string) error { return nil }
func (*workStore) FeedWireJob(context.Context, workdata.Work) (feeddata.WireJob, error) {
	return feeddata.WireJob{}, recorderr.ErrNotFound
}
func (*workStore) AppendFeedWireJob(context.Context, workdata.Work, feeddata.WireDraft) error {
	return recorderr.ErrNotFound
}
func (*workStore) SaveFeedImage(context.Context, workdata.Work, publicwebcontract.Image) (string, error) {
	return "", nil
}

type fixtureFeedRecords struct {
	records map[string]json.RawMessage
	persist func(map[string]json.RawMessage) error
}

func (s *fixtureFeedRecords) LoadFeedRecord(ctx context.Context, work workdata.Work, id string) (json.RawMessage, error) {
	return append(json.RawMessage(nil), s.records[work.ID+"/"+id]...), ctx.Err()
}
func (s *fixtureFeedRecords) SaveFeedRecord(ctx context.Context, work workdata.Work, id string, raw json.RawMessage) error {
	if s.records == nil {
		s.records = map[string]json.RawMessage{}
	}
	s.records[work.ID+"/"+id] = append(json.RawMessage(nil), raw...)
	if s.persist != nil {
		return s.persist(s.records)
	}
	return ctx.Err()
}

func (s *workStore) LoadFeedRecord(ctx context.Context, w workdata.Work, id string) (json.RawMessage, error) {
	return s.fixtureFeedRecords.LoadFeedRecord(ctx, w, id)
}
func (s *workStore) SaveFeedRecord(ctx context.Context, w workdata.Work, id string, body json.RawMessage) error {
	return s.fixtureFeedRecords.SaveFeedRecord(ctx, w, id, body)
}

func (*workStore) SaveObservation(context.Context, workdata.Work, json.RawMessage) error {
	return recorderr.ErrInvalid
}
