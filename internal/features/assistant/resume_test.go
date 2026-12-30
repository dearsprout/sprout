package assistant

import (
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"

	"encoding/json"
)

func fixtureResume(data json.RawMessage) *workdata.Resume {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	var fields map[string]json.RawMessage
	_ = json.Unmarshal(data, &fields)
	key := "conversation"
	if fields["packet"] != nil {
		key = "observation"
	}
	if fields["dailyVersion"] != nil {
		key = "ideas"
	}
	if fields["plan"] != nil {
		key = "feed"
	}
	if key == "conversation" {
		var f runFixture
		if json.Unmarshal(data, &f) == nil {
			v := f.view()
			if len(f.Feed) > 0 && len(f.Messages) > 0 {
				v.Records["feed"], _ = json.Marshal(feeddata.Desk{Plan: json.RawMessage(f.Messages[0].Text()), Generation: f.Feed, Publication: f.Final})
			}
			v.Records["test"] = data
			return v
		}
	}
	return &workdata.Resume{Records: map[string]json.RawMessage{key: data}}
}
func fixtureValue(v any) (*workdata.Resume, error) {
	raw, err := json.Marshal(v)
	return fixtureResume(raw), err
}
