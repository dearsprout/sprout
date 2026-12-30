package identity

import (
	identitydata "github.com/dearsprout/sprout/internal/features/identity/contract"

	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"strings"
)

// Defaults are immutable release resources, never copied into a user's avatar row.
// Filenames use the Sprout prefix in the reference layout; digests pin the media.
//
//go:embed defaults/*
var defaultMedia embed.FS

type MediaFile interface {
	io.ReadSeekCloser
	Stat() (fs.FileInfo, error)
}

type DefaultAsset struct {
	Asset      string `json:"asset"`
	Part       string `json:"part"`
	Appearance string `json:"appearance"`
	File       string `json:"file"`
	SHA256     string `json:"sha256"`
}

type DefaultCatalog struct {
	Stem   string         `json:"stem"`
	Assets []DefaultAsset `json:"assets"`
}

func Defaults() DefaultCatalog {
	data, _ := defaultMedia.ReadFile("defaults/manifest.json")
	var catalog DefaultCatalog
	// The embedded manifest is validated in tests, not user-controlled input.
	_ = json.Unmarshal(data, &catalog)
	return catalog
}

func DefaultPath(asset, part, appearance string) string {
	for _, item := range Defaults().Assets {
		if item.Asset == asset && item.Part == part && item.Appearance == appearance {
			return "assets/avatar/reference/" + item.File
		}
	}
	return ""
}

// ResolveAvatar projects the bundled appearance for an empty/reset avatar. A
// custom avatar never inherits unrelated default status videos or working art.
func ResolveAvatar(avatar identitydata.AvatarState) identitydata.AvatarState {
	if avatar.ImagePath != "" {
		return avatar
	}
	theme := DefaultThemeColor
	avatar.ChatThemeColor = &theme
	avatar.ActiveStem = Defaults().Stem
	avatar.ImagePath = DefaultPath("portrait.base", "still", "light")
	dark := DefaultPath("portrait.base", "still", "dark")
	if avatar.DarkmodeImagePath == nil {
		avatar.DarkmodeImagePath = &dark
	}
	if avatar.WorkingImagePath == nil {
		p := DefaultPath("status.working", "still", "light")
		avatar.WorkingImagePath = &p
	}
	if avatar.WorkingDarkmodeImagePath == nil && *avatar.WorkingImagePath == DefaultPath("status.working", "still", "light") {
		p := DefaultPath("status.working", "still", "dark")
		avatar.WorkingDarkmodeImagePath = &p
	}
	return avatar
}

// Slot resolves the same asset/part/appearance selectors as reference's media route.
// A missing dark slot falls back to light; alpha never falls back.
func Slot(avatar identitydata.AvatarState, asset, part, appearance string) (path, actual string) {
	if appearance == "alpha" {
		return "", appearance
	}
	actual = appearance
	resolve := func(mode string) string {
		if avatar.ImagePath != "" && avatar.Job != nil {
			for i, name := range identitydata.VideoNames() {
				if asset != "status."+name {
					continue
				}
				file := avatar.Job.Assets.Light[i]
				if mode == "dark" {
					file = avatar.Job.Assets.Dark[i]
				} else if i == identitydata.Working {
					// A staged work image may precede its clip. A manual override
					// supersedes both the published and staged versions.
					work := avatar.WorkingImagePath
					if work == nil || (*work != file.Frame && *work != avatar.Job.Assets.Images[identitydata.WorkingImage]) {
						break
					}
				}
				if file.Video == "" && i == identitydata.Idle && mode == "light" && part == "still" {
					return avatar.Job.Assets.Images[identitydata.PortraitImage]
				}
				if file.Video != "" && file.Frame != "" {
					if part == "video" {
						return file.Video
					}
					if part == "still" {
						return file.Frame
					}
				}
			}
		}
		resolved := ResolveAvatar(avatar)
		if part == "still" {
			switch asset {
			case "portrait.base":
				if mode == "dark" {
					if resolved.DarkmodeImagePath != nil {
						return *resolved.DarkmodeImagePath
					}
					return ""
				}
				return resolved.ImagePath
			case "status.working":
				p := resolved.WorkingImagePath
				if mode == "dark" {
					p = resolved.WorkingDarkmodeImagePath
				}
				if p != nil {
					return *p
				}
				return ""
			}
		}
		if part == "video" && asset == "status.working" && (avatar.WorkingImagePath != nil || avatar.WorkingDarkmodeImagePath != nil) {
			return ""
		}
		if part == "video" && mode == "dark" && avatar.DarkmodeImagePath != nil {
			return ""
		}
		if avatar.ImagePath == "" {
			return DefaultPath(asset, part, mode)
		}
		return ""
	}
	path = resolve(appearance)
	if path == "" && appearance == "dark" {
		return resolve("light"), "light"
	}
	return path, actual
}

func (a *Assets) OpenMedia(path string) (MediaFile, string, error) {
	if name, ok := strings.CutPrefix(path, "assets/avatar/reference/"); ok {
		// Fixed catalog only; no arbitrary embed paths or directory access.
		for _, item := range Defaults().Assets {
			if name == item.File {
				file, err := defaultMedia.Open("defaults/" + name)
				if err != nil {
					return nil, "", err
				}
				mime := imageMIME(name)
				if item.Part == "video" {
					mime = "video/mp4"
				}
				return file.(MediaFile), mime, nil
			}
		}
		return nil, "", fs.ErrNotExist
	}
	return a.openUploadedMedia(path)
}
