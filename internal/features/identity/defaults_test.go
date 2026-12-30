package identity

import (
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"

	"crypto/sha256"
	"fmt"
	"image"
	"io"
	"testing"
)

func TestBundledAvatarCatalog(t *testing.T) {
	a := NewAssets(t.TempDir())
	catalog := Defaults()
	if len(catalog.Assets) != 22 {
		t.Fatal("incomplete built-in appearance")
	}
	seen := map[string]bool{}
	for _, item := range catalog.Assets {
		key := item.Asset + "/" + item.Part + "/" + item.Appearance
		if seen[key] {
			t.Fatal("duplicate slot", key)
		}
		seen[key] = true
		path, appearance := Slot(identitydata.AvatarState{}, item.Asset, item.Part, item.Appearance)
		if appearance != item.Appearance {
			t.Fatal(key, "wrong appearance")
		}
		f, mime, err := a.OpenMedia(path)
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(f)
		f.Close()
		if err != nil || fmt.Sprintf("%x", sha256.Sum256(data)) != item.SHA256 {
			t.Fatal(key, "source bytes changed")
		}
		if item.Part == "still" {
			f, _, _ = a.OpenImage(path)
			cfg, _, err := image.DecodeConfig(f)
			f.Close()
			if err != nil || cfg.Width < 960 || cfg.Width != cfg.Height {
				t.Fatal(key, cfg, err)
			}
		} else if mime != "video/mp4" || string(data[4:8]) != "ftyp" {
			t.Fatal(key, "not an MP4")
		}
	}
	if _, _, err := a.OpenMedia("assets/avatar/reference/../manifest.json"); err == nil {
		t.Fatal("unlisted asset exposed")
	}
	if _, _, err := a.OpenImage(DefaultPath("status.idle", "video", "light")); err == nil {
		t.Fatal("video accepted as image")
	}
}

func TestCustomAvatarNeverInheritsDefaultVideo(t *testing.T) {
	a := identitydata.AvatarState{ImagePath: "assets/avatar/custom.png"}
	if p, _ := Slot(a, "status.working", "video", "light"); p != "" {
		t.Fatal("mixed identities")
	}
	if p, actual := Slot(a, "portrait.base", "still", "dark"); p != a.ImagePath || actual != "light" {
		t.Fatal("missing dark fallback")
	}
	if p, _ := Slot(a, "portrait.base", "still", "alpha"); p != "" {
		t.Fatal("alpha must not fall back")
	}
}
