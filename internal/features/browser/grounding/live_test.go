package grounding

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"os"
	"testing"

	inference "github.com/dearsprout/sprout/internal/adapters/model"
	"github.com/dearsprout/sprout/internal/bootstrap/testdata/runtimetest"
	"github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/agent/observation"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/shared/media"
)

// Opt-in: a synthetic image only, no user page, conversation or database.
func TestLiveVisualGrounding(t *testing.T) {
	if os.Getenv("SPROUT_TEST_GROUNDING") != "1" {
		t.Skip("set SPROUT_TEST_GROUNDING with model configuration")
	}
	pic := image.NewRGBA(image.Rect(0, 0, 800, 600))
	draw.Draw(pic, pic.Bounds(), image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(pic, image.Rect(400, 180, 560, 260), image.NewUniform(color.RGBA{0, 80, 255, 255}), image.Point{}, draw.Src)
	var b bytes.Buffer
	if err := png.Encode(&b, pic); err != nil {
		t.Fatal(err)
	}
	img, _, err := media.PrepareModelImage(b.Bytes())
	if err != nil {
		t.Fatal(err)
	}
	m := os.Getenv("SPROUT_TEST_VISION_MODEL")
	client := inference.New(inference.Config{Endpoint: os.Getenv("SPROUT_TEST_VISION_URL"), APIKey: os.Getenv("SPROUT_TEST_VISION_KEY"), Model: m})
	got, err := Bind(func(ctx context.Context, q observation.Task) (llm.Response, error) {
		a, in := observation.Blueprint(agent.Agent{ID: "vision", Model: agent.Model{Ref: m}}, q)
		res, err := runtimetest.New(client, nil).Run(ctx, &a, in, nil)
		if err != nil {
			return llm.Response{}, err
		}
		return llm.Response{Message: res.Final[0].Message}, nil
	}, m)(t.Context(), img, "点击唯一蓝色矩形的中心。")
	if err != nil {
		t.Fatalf("grounding request failed (%T)", err)
	}
	if got.Status != "ok" || got.X < 500 || got.X > 700 || got.Y < 300 || got.Y > 433 {
		t.Fatalf("wrong rectangle: %+v", got)
	}
	t.Logf("model=%s status=%s point=(%d,%d)", m, got.Status, got.X, got.Y)
}
