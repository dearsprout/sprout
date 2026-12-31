package tools

import (
	"bytes"
	"context"
	"image"
	"image/png"
	"strings"
	"testing"

	"github.com/dearsprout/sprout/internal/features/identity"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
)

func TestCurrentAppearanceDoesNotUseOldCandidates(t *testing.T) {
	a := Avatars{assets: identity.NewAssets(t.TempDir())}
	recent := []data.Candidate{{CandidateInfo: data.CandidateInfo{ID: "old", Title: "小猫"}}}
	var calls int
	a.observe = func(_ context.Context, inspect bool, q observation.Task) (string, error) {
		calls++
		if !inspect || len(q.Input) != 1 || len(q.Input[0].Images) != 1 || !q.Input[0].Quoted {
			t.Fatal("missing upload")
		}
		return "蓝色圆球", nil
	}
	var b bytes.Buffer
	if err := png.Encode(&b, image.NewRGBA(image.Rect(0, 0, 80, 80))); err != nil {
		t.Fatal(err)
	}
	path, _, err := a.assets.SaveImage(&b)
	if err != nil {
		t.Fatal(err)
	}
	s := data.AvatarState{ImagePath: path}
	for range 2 {
		if got := a.appearance(t.Context(), s, recent); got.Description != "蓝色圆球" {
			t.Fatal(got)
		}
	}
	if calls != 1 {
		t.Fatal(calls)
	}
	got := a.appearance(t.Context(), data.AvatarState{}, recent)
	if !strings.Contains(got.Description, "新芽") || len(got.Images)+len(got.Videos) > 0 {
		t.Fatal(got)
	}
}
