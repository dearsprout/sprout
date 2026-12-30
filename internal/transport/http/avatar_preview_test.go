package http

import (
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"

	"bytes"
	"encoding/base64"

	"github.com/dearsprout/sprout/internal/features/identity"
	"image"
	"image/color"
	"image/gif"
	"image/jpeg"
	"image/png"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAvatarSmallPreview(t *testing.T) {
	for _, format := range []string{"png", "jpeg", "gif", "webp"} {
		t.Run(format, func(t *testing.T) {
			home := t.TempDir()
			assets := identity.NewAssets(home)
			original := image.NewNRGBA(image.Rect(0, 0, 400, 200))
			for y := 0; y < 200; y++ {
				for x := 0; x < 400; x++ {
					original.Set(x, y, color.NRGBA{R: 255, A: 255})
				}
			}
			var encoded bytes.Buffer
			switch format {
			case "png":
				png.Encode(&encoded, original)
			case "jpeg":
				jpeg.Encode(&encoded, original, nil)
			case "gif":
				gif.Encode(&encoded, original, nil)
			case "webp":
				data, _ := base64.StdEncoding.DecodeString("UklGRhwAAABXRUJQVlA4TA8AAAAvA0AAAAcQ/Y/+ByKi/wEA")
				encoded.Write(data)
			}
			path, _, err := assets.SaveImage(bytes.NewReader(encoded.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			store := &appearanceTestStore{avatar: identitydata.AvatarState{ImagePath: path, Revision: 7}}
			handler := newTestServer(store, Config{Identity: identity.NewDocuments(home), AvatarAssets: assets})
			get := func(query, etag string) *httptest.ResponseRecorder {
				r := httptest.NewRequest("GET", "http://localhost/api/v1/assistant/avatar/image"+query, nil)
				r.Header.Set("If-None-Match", etag)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, r)
				return w
			}
			w := get("?appearance=dark&size=160", "")
			if w.Code != 200 || w.Header().Get("Content-Type") != "image/png" || w.Body.Len() > 128*1024 {
				t.Fatalf("preview %d %s", w.Code, w.Body)
			}
			img, err := png.Decode(bytes.NewReader(w.Body.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			if img.Bounds().Dx() != 160 || img.Bounds().Dy() != 160 {
				t.Fatal(img.Bounds())
			}
			_, _, _, alpha := img.At(80, 0).RGBA()
			red, _, _, a := img.At(80, 80).RGBA()
			if alpha != 0 || red < 60000 || a != 65535 {
				t.Fatal("aspect/alpha changed")
			}
			tag := w.Header().Get("ETag")
			if w.Header().Get("Cache-Control") != revalidateMedia {
				t.Fatal("latest preview must revalidate")
			}
			for _, query := range []string{"?revision=7", "?revision=7&size=160"} {
				if versioned := get(query, ""); versioned.Code != 200 || versioned.Header().Get("Cache-Control") != immutableMedia {
					t.Fatal(query, versioned.Header())
				}
			}
			if unchanged := get("?appearance=dark&size=160", `"other", W/`+tag); unchanged.Code != 304 || unchanged.Body.Len() != 0 {
				t.Fatal("conditional read")
			}
			if other := get("?appearance=dark&size=128", tag); other.Code != 200 || other.Header().Get("ETag") == tag {
				t.Fatal("size validator collision")
			}
			if raw := get("?appearance=dark", ""); !bytes.Equal(raw.Body.Bytes(), encoded.Bytes()) || raw.Header().Get("ETag") == tag {
				t.Fatal("original changed")
			}
			for _, bad := range []string{"0", "257", "-1", "large", ""} {
				if w := get("?size="+bad, ""); w.Code != 400 {
					t.Fatalf("size %q = %d", bad, w.Code)
				}
			}
			store.avatar.Revision++
			if w := get("?appearance=dark&size=160", tag); w.Code != 200 {
				t.Fatal("revision did not refresh")
			}
			store.avatar.ImagePath = ""
			if w := get("?appearance=dark&size=160", tag); w.Code != http.StatusOK || w.Header().Get("ETag") == tag {
				t.Fatal("reset did not restore built-in image")
			}
		})
	}
}
