package editorial

import (
	"strings"

	feeddata "github.com/dearsprout/sprout/internal/features/feed/contract"
)

// Resolve only offered, unambiguous records. In particular, never accept a
// model-authored context summary as evidence or forward all private context to
// the reporter. A story may select no private context.
func SelectedFeedReaderContext(packet *feeddata.ReaderContext, ids []string) ([]feeddata.ReaderContextItem, bool) {
	if len(ids) == 0 {
		return nil, true
	}
	if packet == nil || len(ids) > 6 {
		return nil, false
	}
	selected := make([]feeddata.ReaderContextItem, 0, len(ids))
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || len(id) > 512 || seen[id] {
			return nil, false
		}
		seen[id] = true
		var found *feeddata.ReaderContextItem
		for i := range packet.Items {
			item := &packet.Items[i]
			if item.ID != id {
				continue
			}
			if found != nil || strings.TrimSpace(item.Text) == "" || len(item.Text) > 4096 {
				return nil, false
			}
			found = item
		}
		if found == nil {
			return nil, false
		}
		selected = append(selected, *found)
	}
	return selected, true
}
