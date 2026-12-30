package feed

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"strings"
)

func DecodeCursor(value string) (*feeddata.Cursor, error) {
	if value == "" {
		return nil, nil
	}
	if len(value) > 1024 {
		return nil, recorderr.ErrInvalid
	}
	data, err := base64.RawURLEncoding.DecodeString(value)
	var result feeddata.Cursor
	if err != nil || json.Unmarshal(data, &result) != nil || result.PublishedAt.IsZero() || !feeddata.ValidID(result.ID) {
		return nil, recorderr.ErrInvalid
	}
	return &result, nil
}

func ParseDraft(text string) (feeddata.Draft, error) {
	text = strings.TrimSpace(text)
	if strings.HasPrefix(text, "```json\n") && strings.HasSuffix(text, "```") {
		text = strings.TrimSpace(strings.TrimSuffix(strings.TrimPrefix(text, "```json\n"), "```"))
	}
	var draft feeddata.Draft
	if len(text) > 96_000 || json.Unmarshal([]byte(text), &draft) != nil {
		return draft, fmt.Errorf("%w: invalid feed draft", recorderr.ErrInvalid)
	}
	return normalizeDraft(draft)
}

func ParsePublication(text string) (feeddata.Publication, error) {
	var publication feeddata.Publication
	if len(text) > 512*1024 || json.Unmarshal([]byte(text), &publication) != nil ||
		publication.Drafts == nil || len(publication.Drafts) > feeddata.MaxDrafts {
		return feeddata.Publication{}, fmt.Errorf("%w: invalid feed publication", recorderr.ErrInvalid)
	}
	for i, draft := range publication.Drafts {
		var err error
		publication.Drafts[i], err = normalizeDraft(draft)
		if err != nil {
			return feeddata.Publication{}, err
		}
	}
	return publication, nil
}

func normalizeDraft(draft feeddata.Draft) (feeddata.Draft, error) {
	draft.Title = strings.TrimSpace(draft.Title)
	draft.Body = strings.TrimSpace(draft.Body)
	draft.Why = strings.TrimSpace(draft.Why)
	draft.Category = strings.TrimSpace(draft.Category)
	draft.SourceURL = strings.TrimSpace(draft.SourceURL)
	if !feeddata.ValidText(draft.Title, 200) || !feeddata.ValidText(draft.Body, 12000) || !feeddata.ValidText(draft.Why, 800) ||
		(draft.Category != "" && !feeddata.ValidText(draft.Category, 60)) {
		return feeddata.Draft{}, fmt.Errorf("%w: feed draft must contain a title, body and publication reason", recorderr.ErrInvalid)
	}
	if draft.SourceURL != "" && !feeddata.ValidSourceURL(draft.SourceURL) {
		return feeddata.Draft{}, fmt.Errorf("%w: invalid source URL", recorderr.ErrInvalid)
	}
	var err error
	draft.Editorial, err = draft.Editorial.Normalize(draft.SourceURL)
	return draft, err
}
