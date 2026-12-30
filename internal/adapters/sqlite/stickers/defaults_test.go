package stickers_test

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"unicode/utf8"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	"github.com/dearsprout/sprout/internal/features/stickers"
	data "github.com/dearsprout/sprout/internal/features/stickers/contract"
	"github.com/dearsprout/sprout/internal/shared/record"
)

func TestDefaultStickers(t *testing.T) {
	s, ctx := sqltest.Database(t)
	home := t.TempDir()
	lib := library(t, s, home, nil)
	list, err := lib.List(ctx)
	sqltest.Require(t, err)
	if len(list) != 13 {
		t.Fatalf("got %d default stickers", len(list))
	}
	if _, err := s.NextSticker(ctx); !errors.Is(err, data.ErrNotFound) {
		t.Fatal("unexpected description work", err)
	}

	// Check the actual installed bytes, metadata and order against the source files.
	const dir = "../../../features/stickers/defaults"
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	sqltest.Require(t, err)
	var items []struct{ File, Title, Description string }
	sqltest.Require(t, json.Unmarshal(b, &items))
	files, err := filepath.Glob(filepath.Join(dir, "*.gif"))
	sqltest.Require(t, err)
	if len(items) != len(list) || len(files) != len(items) {
		t.Fatal("manifest, GIFs, installed", len(items), len(files), len(list))
	}
	for i, item := range items {
		path := filepath.Join(dir, item.File)
		index := slices.Index(files, path)
		if index < 0 || filepath.Base(path) != item.File {
			t.Fatal("unmatched GIF", item.File)
		}
		files = slices.Delete(files, index, index+1)
		if n := utf8.RuneCountInString(item.Title); n < 2 || n > 8 {
			t.Fatal(item.Title)
		}
		if n := utf8.RuneCountInString(item.Description); n < 1 || n > 80 {
			t.Fatal(item.Description)
		}
		v := list[i]
		if v.Title != item.Title || v.Description != item.Description || !v.Favorite || v.CreatedBy != "assistant" ||
			!v.Animated || v.MediaType != "image/gif" || v.Describing || i > 0 && !list[i-1].CreatedAt.After(v.CreatedAt) {
			t.Fatalf("default %d: %+v", i, v)
		}
		raw, err := os.ReadFile(path)
		sqltest.Require(t, err)
		content, err := lib.Content(ctx, v.ID)
		sqltest.Require(t, err)
		if !bytes.Equal(raw, content.Bytes) {
			t.Fatal("GIF changed", item.File)
		}
	}
	restart := func(want []data.Sticker) {
		t.Helper()
		sqltest.Require(t, lib.Close())
		lib = library(t, s, home, nil)
		got, err := lib.List(ctx)
		sqltest.Require(t, err)
		if !slices.Equal(got, want) {
			t.Fatalf("unexpected stickers after restart: %+v", got)
		}
	}
	restart(list)
	removed, err := s.StickerContent(ctx, list[0].ID)
	sqltest.Require(t, err)
	sqltest.Require(t, lib.Delete(ctx, removed.ID))
	// A stale opener that missed the deletion must also leave the row alone.
	removed.ID = record.NewID()
	sqltest.Require(t, s.InsertStickerIfAbsent(ctx, removed))
	favorite, title, desc := false, "新名字", "保留我的描述"
	list[1], err = lib.Update(ctx, list[1].ID, data.StickerChange{Favorite: &favorite, Title: &title, Description: &desc})
	sqltest.Require(t, err)
	if list[1].Favorite || list[1].Title != title || list[1].Description != desc {
		t.Fatal("edit did not apply", list[1])
	}
	before, err := lib.Content(ctx, list[1].ID)
	sqltest.Require(t, err)
	for _, hash := range []string{removed.SHA256, before.SHA256} {
		sqltest.Require(t, os.Remove(filepath.Join(home, "stickers", hash)))
	}
	restart(list[1:])
	after, err := lib.Content(ctx, list[1].ID)
	sqltest.Require(t, err)
	if !bytes.Equal(before.Bytes, after.Bytes) {
		t.Fatal("missing GIF was not repaired")
	}
	if _, err := os.Stat(filepath.Join(home, "stickers", removed.SHA256)); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("deleted GIF was rewritten", err)
	}
}

func TestDefaultStickerUpgradeAndInterruptedRegistration(t *testing.T) {
	s, ctx := sqltest.Database(t)
	home := t.TempDir()
	raw := raster(t, 17)
	hash := fmt.Sprintf("%x", sha256.Sum256(raw))
	sqltest.Require(t, os.Mkdir(filepath.Join(home, "stickers"), 0700))
	sqltest.Require(t, os.WriteFile(filepath.Join(home, "stickers", hash), raw, 0600))
	user, _, err := s.SaveSticker(ctx, data.Record{SHA256: hash, Sticker: data.Sticker{
		ID: record.NewID(), Title: "旧收藏", Description: "我的图片", Favorite: true, CreatedBy: "user",
		MediaType: "image/png", Width: 36, Height: 32,
	}}, nil, nil)
	sqltest.Require(t, err)

	// Fail one insert after its file is in place. Other entries must still install.
	_, err = s.Pool.ExecContext(ctx, `CREATE TRIGGER interrupt BEFORE INSERT ON stickers
 WHEN NEW.title='早上好' BEGIN SELECT RAISE(FAIL, 'interrupted'); END`)
	sqltest.Require(t, err)
	lib := library(t, s, home, nil)
	partial, err := lib.List(ctx)
	sqltest.Require(t, err)
	if len(partial) != 13 || partial[0] != user {
		t.Fatalf("upgrade: %+v", partial)
	}
	sqltest.Require(t, lib.Close())
	_, err = s.Pool.ExecContext(ctx, "DROP TRIGGER interrupt")
	sqltest.Require(t, err)

	done := make(chan error, 2)
	for range 2 {
		go func() {
			lib, err := stickers.New(ctx, home, s, nil, nil)
			if err == nil {
				err = lib.Close()
			}
			done <- err
		}()
	}
	for range 2 {
		sqltest.Require(t, <-done)
	}
	full, err := s.Stickers(ctx)
	sqltest.Require(t, err)
	if len(full) != 14 || full[2].Title != "早上好" || !slices.Equal(full[:2], partial[:2]) || !slices.Equal(full[3:], partial[2:]) {
		t.Fatalf("unexpected stickers after resume: %+v", full)
	}
	for _, v := range full {
		r, err := s.StickerContent(ctx, v.ID)
		sqltest.Require(t, err)
		b, err := os.ReadFile(filepath.Join(home, "stickers", r.SHA256))
		sqltest.Require(t, err)
		if fmt.Sprintf("%x", sha256.Sum256(b)) != r.SHA256 {
			t.Fatal("bad sticker content", r.ID)
		}
	}
}
