package feed

import (
	"context"
	"fmt"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	proactivitydata "github.com/dearsprout/sprout/internal/features/proactivity/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"slices"
	"strings"
	"unicode/utf8"
)

func CurrentDraftContext(ctx context.Context, reader feeddata.PublicationReader, workID string, plan feeddata.Plan, drafts []feeddata.Draft, editorial feeddata.FinalEditorialContext) ([]feeddata.Draft, []string, error) {
	if len(drafts) == 0 {
		return drafts, nil, nil
	}
	if plan.Trigger != feeddata.TriggerManual {
		revision, err := reader.Revision(ctx)
		if err != nil {
			return nil, nil, err
		}
		if revision != plan.PromptRevision {
			return nil, []string{"publication_preferences_changed"}, nil
		}
	}
	byDraft := map[string][]string{}
	topics := map[string]string{}
	for _, s := range editorial.Stories {
		if s.Draft == nil {
			continue
		}
		key := proactivitydata.Digest(*s.Draft)
		if _, exists := byDraft[key]; exists {
			return nil, nil, recorderr.ErrInvalid
		}
		byDraft[key] = s.Assignment.ContextIDs
		topics[key] = s.Assignment.Topic
	}
	saved := make(map[string]feeddata.ReaderContextItem)
	if plan.ReaderContext != nil {
		for _, item := range plan.ReaderContext.Items {
			saved[item.ID] = item
		}
	}
	verified := make(map[string]bool)
	var sessionID string
	var primary bool
	var memory *feeddata.ReaderContext
	var kept []feeddata.Draft
	var rejected []string
	for _, draft := range drafts {
		key := proactivitydata.Digest(draft)
		ids, bound := byDraft[key]
		if !bound || len(ids) > 6 {
			return nil, nil, recorderr.ErrInvalid
		}
		if len(ids) > 0 && sessionID == "" {
			var err error
			sessionID, primary, err = reader.Session(ctx, workID)
			if err != nil {
				return nil, nil, err
			}
		}
		valid := true
		for _, id := range ids {
			if !primary {
				valid = false
				break
			}
			if current, ok := verified[id]; ok {
				if !current {
					valid = false
					break
				}
				continue
			}
			item, ok := saved[id]
			if !ok {
				return nil, nil, recorderr.ErrInvalid
			}
			if item.Kind == "memory" && memory == nil {
				memory = &feeddata.ReaderContext{}
				// A missing or unavailable current memory invalidates only
				// drafts that actually relied on it.
				_ = AppendMemory(reader.Memory(), memory)
			}
			current, err := currentFeedReaderItem(ctx, reader, sessionID, item, memory)
			if err != nil {
				return nil, nil, err
			}
			verified[id] = current
			if !current {
				valid = false
				break
			}
		}
		if valid {
			draft.Icon = feeddata.IconHint(ResolveIcon(topics[key], draft))
			kept = append(kept, draft)
		} else if !slices.Contains(rejected, "publication_reader_context_changed") {
			rejected = append(rejected, "publication_reader_context_changed")
		}
	}
	return kept, rejected, nil
}

func currentFeedReaderItem(ctx context.Context, reader feeddata.PublicationReader, sessionID string, saved feeddata.ReaderContextItem, memory *feeddata.ReaderContext) (bool, error) {
	var item feeddata.ReaderContextItem
	var err error
	switch saved.Kind {
	case "goal":
		id, ok := strings.CutPrefix(saved.ID, "goal:"+sessionID+":")
		if !ok || id == "" {
			return false, recorderr.ErrInvalid
		}
		var exists bool
		item, exists, err = reader.Goal(ctx, sessionID, id)
		if err != nil || !exists {
			return false, err
		}
	case "memory":
		if memory != nil {
			for _, candidate := range memory.Items {
				if candidate.ID == saved.ID {
					return sameFeedContextItem(candidate, saved), nil
				}
			}
		}
		return false, nil
	default:
		return false, recorderr.ErrInvalid
	}

	return sameFeedContextItem(item, saved), err
}

func sameFeedContextItem(current, saved feeddata.ReaderContextItem) bool {
	return current.ID == saved.ID && current.Kind == saved.Kind && current.Text == saved.Text &&
		current.At.Equal(saved.At) && current.Role == saved.Role && current.Status == saved.Status && current.Source == saved.Source
}

func AppendMemory(private *proactivitydata.UserContext, packet *feeddata.ReaderContext) error {

	if private == nil {
		return nil
	}
	if private.Unavailable {
		return fmt.Errorf("background reader context unavailable")
	}
	packet.MemoryVersion = private.Version
	remaining := strings.TrimSpace(private.Memory)
	for n := 0; remaining != "" && n < 12; n++ {
		part := remaining
		if len(part) > feeddata.ReaderTextBytes {
			n := feeddata.ReaderTextBytes
			for !utf8.RuneStart(part[n]) {
				n--
			}
			part = part[:n]
		}
		packet.Items = append(packet.Items, feeddata.ReaderContextItem{
			ID: fmt.Sprintf("memory:%s:%d", private.Version, n), Kind: "memory",
			Text: part, Source: "instance_memory",
		})
		remaining = remaining[len(part):]
	}
	return nil
}
