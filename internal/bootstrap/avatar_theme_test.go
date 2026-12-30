package bootstrap

import (
	"bytes"
	"encoding/json"
	"image"
	"image/color"
	"image/png"
	"mime/multipart"
	"net/http/httptest"
	"testing"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	data "github.com/dearsprout/sprout/internal/features/identity/contract"
)

func TestAvatarThemeLifecycle(t *testing.T) {
	ctx := t.Context()
	f := newSkinFixture(t)
	f.start()
	h := f.handler()
	get := func() data.AvatarState {
		v, err := f.db.Avatar(ctx)
		sqltest.Require(t, err)
		return v
	}
	check := func(field string, body []byte, want string) {
		t.Helper()
		req := httptest.NewRequest("GET", "http://localhost/api/v1/assistant/identity", nil)
		if field != "" {
			var b bytes.Buffer
			form := multipart.NewWriter(&b)
			sqltest.Require(t, form.WriteField(field, string(body)))
			sqltest.Require(t, form.Close())
			req = httptest.NewRequest("PUT", "http://localhost/api/v1/assistant/avatar", &b)
			req.Header.Set("Content-Type", form.FormDataContentType())
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		var got struct {
			Avatar struct{ ChatThemeColor string }
		}
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil || got.Avatar.ChatThemeColor != want {
			t.Fatal(field, w.Code, w.Body.String())
		}
	}
	picture := func(c color.NRGBA) []byte {
		img := image.NewNRGBA(image.Rect(0, 0, 20, 20))
		for y := range 20 {
			for x := range 20 {
				palette := []color.NRGBA{{R: 255}, {R: 253, G: 251, B: 252, A: 255}, {R: 3, G: 8, B: 1, A: 255}, {R: 130, G: 144, B: 138, A: 255}, c, c, c, {B: 255, A: 255}}
				img.SetNRGBA(x, y, palette[x%8])
			}
		}
		var b bytes.Buffer
		sqltest.Require(t, png.Encode(&b, img))
		return b.Bytes()
	}
	check("", nil, "#e3dbd2")
	red := picture(color.NRGBA{R: 240, G: 12, B: 10, A: 255})
	green := picture(color.NRGBA{G: 255, A: 255})
	check("image", red, "#f8c8c8")
	check("darkmodeImage", green, "#f8c8c8")
	check("chatThemeColorOverride", []byte("#123456"), "#f8c8c8")
	check("image", green, "#c8f8c8")
	after := get()
	if after.ChatThemeColor == nil || *after.ChatThemeColor != "#c8f8c8" || after.ChatThemeColorOverride == nil || *after.ChatThemeColorOverride != "#123456" {
		t.Fatal(after)
	}
	check("removeImage", []byte("true"), "#e3dbd2")
	if get().ChatThemeColor != nil {
		t.Fatal("stale avatar color")
	}
}
