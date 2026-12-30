package dispatch

import (
	"slices"

	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/shared/media"
)

// CurrentImages drops stale screenshots from the model projection only.
// The log retains every original attachment reference.
func CurrentImages(items []agent.Item) []agent.Item {
	out := slices.Clone(items)
	seen := false
	for i := len(out) - 1; i >= 0; i-- {
		if seen {
			out[i].Images = slices.DeleteFunc(slices.Clone(out[i].Images), func(img media.ModelImage) bool { return img.Source == "browser" })
		}
		if slices.ContainsFunc(out[i].Images, func(img media.ModelImage) bool { return img.Source == "browser" }) {
			seen = true
		}
	}
	return out
}
