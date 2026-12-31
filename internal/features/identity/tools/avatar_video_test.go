package tools

import (
	"context"
	"strings"
	"testing"

	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	prompts "github.com/dearsprout/sprout/internal/features/prompts/contract"
	"github.com/dearsprout/sprout/internal/shared/media"
)

func TestMotionPromptUsesInputAndAnatomy(t *testing.T) {
	for _, tc := range []struct {
		mode, species, input, anatomy string
		limbs                         bool
	}{
		{media.VideoEnds, "anthropomorphic_animal", "motion-ends", "motion-human", true},
		{media.VideoFirst, "natural_animal", "motion-first", "motion-animal", true},
		{media.VideoReference, "object", "motion-reference", "motion-formless", false},
	} {
		t.Run(tc.mode, func(t *testing.T) {
			job := data.AvatarJob{Species: tc.species, HasLimbs: tc.limbs}
			job.Motion.Profile.Mode = tc.mode
			working := "motion-working"
			if !tc.limbs {
				working = "motion-working-formless"
			}
			if got, want := motionPrompt(t.Context(), job, data.Working), prompts.Block("avatar/"+working); want == "" || !strings.HasSuffix(got, want) {
				t.Errorf("expected %s for %s", working, tc.species)
			}
			blocks := []string{"motion", tc.input, tc.anatomy, "motion-making"}
			for i, block := range blocks {
				blocks[i] = prompts.Block("avatar/" + block)
			}
			if got, want := motionPrompt(context.Background(), job, data.Making), strings.Join(blocks, "\n"); got != want {
				t.Errorf("motion prompt did not use the %s input and %s anatomy blocks", tc.input, tc.anatomy)
			}
		})
	}
}
