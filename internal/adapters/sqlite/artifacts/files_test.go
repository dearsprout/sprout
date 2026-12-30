package artifacts_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"image"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	artifacts "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chat "github.com/dearsprout/sprout/internal/features/chat/contract"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func TestArtifactFiles(t *testing.T) {
	s, ctx := sqltest.Database(t)
	main, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	side, err := s.CreateSession(ctx, chat.SessionInput{Kind: chat.SessionSideChat})
	sqltest.Require(t, err)
	var pic bytes.Buffer
	sqltest.Require(t, png.Encode(&pic, image.NewGray(image.Rect(0, 0, 2, 2))))
	dir := filepath.Join(filepath.Dir(os.Getenv("SPROUT_TEST_DATABASE_PATH")), "workspace", "artifacts")
	path := filepath.Join(dir, fmt.Sprintf("%x.png", sha256.Sum256(pic.Bytes())))
	add := func(sid, req string) string {
		got, _, err := s.ImportImage(ctx, sid, artifacts.ImageImport{RequestID: req, Name: "pic.png", Content: pic.Bytes()})
		sqltest.Require(t, err)
		return got.Artifact.ID
	}
	id := add(main.ID, "1")
	orig, err := os.Stat(path)
	sqltest.Require(t, err)
	add(side.ID, "2")
	sqltest.Require(t, s.DeleteArtifact(ctx, main.ID, id))
	info, err := os.Stat(path)
	sqltest.Require(t, err)
	if !os.SameFile(info, orig) {
		t.Fatal("duplicate file rewritten")
	}
	sqltest.Require(t, s.DeleteSession(ctx, side.ID))
	if _, err = os.Stat(path); err != nil {
		t.Fatal("soft deletion removed file", err)
	}
	id = add(main.ID, "3")
	api := server.New(s, server.Config{})
	check := func(status int) {
		req := httptest.NewRequest("GET", "http://localhost/api/v1/sessions/"+main.ID+"/artifacts/"+id+"/content", nil)
		req.Header.Set("If-None-Match", `"image-`+id+`"`)
		w := httptest.NewRecorder()
		api.ServeHTTP(w, req)
		if w.Code != status || status == 404 && !strings.Contains(w.Body.String(), `"code":"artifact_file_missing"`) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	check(304)
	sqltest.Require(t, os.WriteFile(path, make([]byte, pic.Len()), 0600))
	check(404)
	sqltest.Require(t, os.Remove(path))
	check(404)
	other := filepath.Join(dir, "other.png")
	sqltest.Require(t, os.WriteFile(other, pic.Bytes(), 0600))
	sqltest.Require(t, os.Symlink(other, path))
	check(404)
	sqltest.Require(t, os.Remove(path))
	sqltest.Require(t, os.Rename(other, path))
	past := time.Now().Add(-25 * time.Hour)
	old := filepath.Join(dir, strings.Repeat("a", 64)+".mp3")
	young := filepath.Join(dir, strings.Repeat("b", 64)+".mp3")
	for _, p := range []string{old, young, other} {
		sqltest.Require(t, os.WriteFile(p, []byte{1}, 0600))
	}
	for _, p := range []string{old, other, path} {
		sqltest.Require(t, os.Chtimes(p, past, past))
	}
	sqltest.Require(t, s.Migrate(ctx))
	for _, p := range []string{young, other, path} {
		_, err = os.Stat(p)
		sqltest.Require(t, err)
	}
	if _, err = os.Stat(old); !os.IsNotExist(err) {
		t.Fatal("orphan not removed")
	}
}
