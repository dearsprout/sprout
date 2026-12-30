package assistant

import (
	"context"
	"encoding/json"
	"log/slog"
	"slices"
	"strings"

	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

func (r *Runtime) LogInventory(ctx context.Context) {
	// Capture the configured, device-independent chat inventory without creating a turn.
	snapshot := r.currentPromptContext(ctx)
	w := workdata.Work{Submission: workdata.Submission{Kind: workdata.KindChat}}
	grants := r.named("chat").Tools
	var resident []string
	for _, spec := range r.tools.DeferredSpecs(snapshot, w, nil) {
		if allowed(grants, spec.Name) {
			resident = append(resident, spec.Name)
		}
	}
	slices.Sort(resident)
	groups, _ := json.Marshal(r.tools.Namespaces(snapshot, w))
	slog.InfoContext(ctx, "chat tool inventory", "resident", strings.Join(resident, ","), "namespaces", string(groups))
}
