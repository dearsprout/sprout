package feed

import (
	"encoding/json"
	"errors"
	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func DeskFor(view *workdata.Resume) (feeddata.Desk, error) {
	var d feeddata.Desk
	if view == nil || json.Unmarshal(view.Records["feed"], &d) != nil || len(d.Plan) == 0 {
		return d, errors.New("missing editorial plan")
	}
	return d, nil
}
