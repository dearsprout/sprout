package artifacts_test

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"image"
	"image/png"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	fileexec "github.com/dearsprout/sprout/internal/adapters/exec/files"
	"github.com/dearsprout/sprout/internal/adapters/sqlite"
	"github.com/dearsprout/sprout/internal/bootstrap/policies"
	sqltest "github.com/dearsprout/sprout/internal/bootstrap/testdata/sqlitetest"
	toolspkg "github.com/dearsprout/sprout/internal/bootstrap/tools"
	artifactsdata "github.com/dearsprout/sprout/internal/features/artifacts/contract"
	chatdata "github.com/dearsprout/sprout/internal/features/chat/contract"
	"github.com/dearsprout/sprout/internal/features/delegation/roles"
	promptdata "github.com/dearsprout/sprout/internal/features/prompts/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/prompt"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func silentWAV() []byte {
	body := make([]byte, 44+1600)
	copy(body, "RIFF")
	copy(body[8:], "WAVEfmt ")
	copy(body[36:], "data")
	for i, v := range map[int]uint32{4: 1636, 16: 16, 20: 1 | 1<<16, 24: 8000, 28: 16000, 32: 2 | 16<<16, 40: 1600} {
		binary.LittleEndian.PutUint32(body[i:], v)
	}
	return body
}

func TestPresent(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	root := t.TempDir()
	files, err := fileexec.Open(root, t.TempDir(), nil)
	sqltest.Require(t, err)
	defer files.Close()
	reg := toolspkg.New(s, nil, nil, nil, nil, nil, toolspkg.WithWorkspaceFiles(files))
	claim := func() workdata.Work {
		w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "声音"})
		sqltest.Require(t, err)
		return sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	}
	w := claim()
	initial := map[string]bool{}
	for _, spec := range reg.DeferredSpecs(ctx, w, nil) {
		initial[spec.Name] = true
	}
	style, err := prompt.FilterTools(promptdata.Resolve(ctx, "session/style"), initial)
	sqltest.Require(t, err)
	loaded := func(w workdata.Work) bool {
		return slices.ContainsFunc(reg.DeferredSpecs(ctx, w, []string{"artifact"}), func(spec llm.Tool) bool { return spec.Name == artifactsdata.Present })
	}
	if !initial[artifactsdata.Present] || !strings.Contains(style, artifactsdata.Present) || !loaded(w) {
		t.Fatal("present must be resident in chat")
	}
	for _, bg := range []workdata.Submission{{Kind: "chat", Scheduled: true}, {Kind: "chat", BackgroundSilent: true}, {Kind: "subagent", DelegationDepth: 2}} {
		if loaded(workdata.Work{Submission: bg}) {
			t.Fatal("present available outside chat")
		}
	}
	invoke := func(w workdata.Work, id, src string) string {
		return sqltest.Invoke(reg, ctx, w, tool.Call{ToolCall: llm.ToolCall{ID: id, Name: artifactsdata.Present, Arguments: fmt.Sprintf(`{"path":%q,"name":"雨声.wav"}`, src)}})
	}
	path := filepath.Join(root, "test.mp3")
	outside := filepath.Join(t.TempDir(), "outside.wav")
	data := silentWAV()
	sqltest.Require(t, os.WriteFile(outside, data, 0600))
	sqltest.Require(t, os.Symlink(outside, filepath.Join(root, "link.wav")))
	for _, p := range []string{"link.wav", outside, "../outside.wav"} {
		if got := invoke(w, "escape", p); !strings.Contains(got, `"error"`) {
			t.Fatal("path escape", got)
		}
	}
	sqltest.Require(t, os.WriteFile(path, []byte("text"), 0600))
	sqltest.Require(t, os.Truncate(path, media.MaxAudioBytes+1))
	if got := invoke(w, "big", path); !strings.Contains(got, "32 MiB") {
		t.Fatal(got)
	}
	sqltest.Require(t, os.WriteFile(path, data, 0600))
	raw := invoke(w, "one", path)
	var receipt artifactsdata.Receipt
	sqltest.Require(t, json.Unmarshal([]byte(raw), &receipt))
	if !regexp.MustCompile("^[0-9a-f]{32}$").MatchString(receipt.ID) || strings.Contains(raw, "embed_token") || receipt.Size != len(data) || receipt.MediaType != "audio/wav" || receipt.Name != "雨声.wav" || invoke(w, "one", path) != raw {
		t.Fatal(raw)
	}
	sqltest.Require(t, os.Remove(path))
	recovered, ok, err := reg.RecoverInterruptedEffect(ctx, w, tool.Call{ToolCall: llm.ToolCall{ID: "one", Name: artifactsdata.Present, Arguments: fmt.Sprintf(`{"path":%q,"name":"雨声.wav"}`, path)}})
	sqltest.Require(t, err)
	if !ok || recovered != raw {
		t.Fatal("lost receipt after removing source", recovered)
	}
	messages, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	last := messages[len(messages)-1]
	if len(messages) != 2 || last.Text != "" || len(last.Attachments) != 1 || len(last.Cards) != 0 {
		t.Fatalf("message: %+v", last)
	}
	sqltest.Require(t, s.Finish(ctx, w, "结尾", ""))
	messages, err = s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(messages) != 3 || messages[2].Text != "结尾" || len(messages[2].Attachments) != 0 {
		t.Fatal(messages)
	}
	item := last.Attachments[0]
	if artifactsdata.Result(item) != receipt || item.DurationMS != 100 || item.HasThumbnail || item.Size != len(data) {
		t.Fatal(item)
	}
	events, err := s.Events(ctx, session.ID, 0, 50)
	sqltest.Require(t, err)
	found := false
	for _, e := range events {
		if e.Type == "message.created" && sqltest.EventMessage(t, e).ID == last.ID {
			var replay chatdata.Message
			sqltest.Require(t, json.Unmarshal(e.Data, &replay))
			found = sqltest.EventMessage(t, e).Text == "" && len(replay.Attachments) == 1 && replay.Attachments[0] == item
		}
	}
	if !found {
		t.Fatal("audio missing from replay")
	}
	if hits, err := s.SearchMessages(ctx, "[音频] 雨声.wav", 10); err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
	fork, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Mode: chatdata.SessionFork, SourceSessionID: session.ID, SourceMessageID: last.ID})
	sqltest.Require(t, err)
	inherited, err := s.Messages(ctx, fork.ID, 1)
	sqltest.Require(t, err)
	if len(inherited) != 1 || inherited[0].Text != artifactsdata.Label(item) || len(inherited[0].Attachments) != 0 {
		t.Fatal("incorrect fork summary", inherited)
	}
	w = claim()
	read := sqltest.Invoke(reg, ctx, w, tool.Call{ToolCall: llm.ToolCall{ID: "read", Name: "file.read", Arguments: fmt.Sprintf(`{"path":"artifact:%s"}`, item.ID)}})
	if !strings.Contains(read, item.ID) || !strings.Contains(read, item.MediaType) || strings.Contains(read, item.Path) || len(read) > 512 {
		t.Fatal(read)
	}
	history, err := s.HistoryForWork(ctx, w, 10)
	sqltest.Require(t, err)
	items := workdata.ConversationHistory(history)
	model := items[len(items)-2]
	if !strings.Contains(model.Text(), artifactsdata.AudioLabel(item)) || strings.Contains(model.Text(), item.Path) || len(model.Images)+len(model.AttachmentRefs) != 0 {
		t.Fatal(model)
	}
	modified := bytes.Clone(data)
	modified[44] = 1
	sqltest.Require(t, os.WriteFile(path, modified, 0600))
	var next artifactsdata.Receipt
	sqltest.Require(t, json.Unmarshal([]byte(invoke(w, "two", "test.mp3")), &next))
	if next.ID == "" || next.ID == item.ID {
		t.Fatal(next)
	}
	sqltest.Require(t, s.Finish(ctx, w, "更新好了", ""))
	list, err := s.Artifacts(ctx, session.ID)
	sqltest.Require(t, err)
	if len(list) != 2 || list[0].ID != next.ID || list[1].ID != item.ID {
		t.Fatal(list)
	}
	app := server.New(s, server.Config{})
	request := func(method, suffix, header, value string, code int) *httptest.ResponseRecorder {
		t.Helper()
		req := httptest.NewRequest(method, "http://localhost/api/v1/sessions/"+session.ID+"/artifacts/"+item.ID+"/content"+suffix, nil)
		if header != "" {
			req.Header.Set(header, value)
		}
		rec := httptest.NewRecorder()
		app.ServeHTTP(rec, req)
		if rec.Code != code {
			t.Fatalf("got %d want %d", rec.Code, code)
		}
		return rec
	}
	response := request("GET", "?download=1", "", "", 200)
	tag := fmt.Sprintf(`"%x"`, sha256.Sum256(data))
	if !bytes.Equal(response.Body.Bytes(), data) || response.Header().Get("Content-Type") != "audio/wav" || response.Header().Get("ETag") != tag || !strings.Contains(response.Header().Get("Cache-Control"), "immutable") || !strings.HasPrefix(response.Header().Get("Content-Disposition"), "attachment;") {
		t.Fatal(response.Header())
	}
	if r := request("GET", "", "Range", "bytes=1-17", 206); !bytes.Equal(r.Body.Bytes(), data[1:18]) || r.Header().Get("Content-Range") != "bytes 1-17/1644" {
		t.Fatal(r.Header())
	}
	if r := request("HEAD", "", "", "", 200); r.Body.Len() != 0 || r.Header().Get("Content-Length") != "1644" {
		t.Fatal(r.Header())
	}
	request("GET", "", "If-None-Match", tag, 304)
	sqltest.Require(t, s.DeleteArtifact(ctx, session.ID, item.ID))
	request("GET", "", "If-None-Match", tag, 410)

	parent := claim()
	child, err := sqltest.SubmitDelegation(s, ctx, parent, workdata.Submission{ID: record.NewID(), SessionID: session.ID, ParentID: parent.ID, Kind: "subagent", Text: "写份记录"})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	sqltest.Require(t, s.Finish(ctx, parent, "我来处理。", ""))
	var delegated artifactsdata.Receipt
	if loaded(child) {
		t.Fatal("present must have the same scope as image generation")
	}
	raw = sqltest.Invoke(reg, ctx, child, tool.Call{ToolCall: llm.ToolCall{ID: "delegate", Name: "artifact.write", Arguments: `{"no_overwrite":true,"path":"notes.md","content":"Hello"}`}})
	sqltest.Require(t, json.Unmarshal([]byte(raw), &delegated))
	nested := child
	nested.DelegationDepth = 2
	for i, args := range []string{`{"path":"second.md","content":"new"}`, `{"path":"second.md","content":"new","no_overwrite":true}`, `{"path":"notes.md","content":"revised"}`} {
		result := sqltest.Invoke(reg, ctx, nested, tool.Call{ToolCall: llm.ToolCall{ID: record.NewID(), Name: "artifact.write", Arguments: args}})
		if strings.Contains(result, `"error"`) != (i < 2) {
			t.Fatalf("nested write %s = %s", args, result)
		}
	}
	sqltest.Require(t, s.Finish(ctx, child, "记录已附上", ""))
	delivery := sqltest.ClaimDelegationFixture(t, s, ctx, sqltest.AssertDelegationCount(t, s, ctx, parent.ID, 1).ID)
	children, err := s.DelegatedResults(ctx, delivery)
	sqltest.Require(t, err)
	handoff, err := roles.DelegationHandoff(parent.Text, children)
	sqltest.Require(t, err)
	if delegated.ID == "" || !strings.Contains(handoff, `"artifact_id":"`+delegated.ID+`"`) || strings.Contains(handoff, "embed_token") {
		t.Fatal(handoff)
	}
	sqltest.Require(t, s.Finish(ctx, delivery, "已整理好", ""))
	messages, err = s.Messages(ctx, session.ID, 1)
	sqltest.Require(t, err)
	if len(messages) != 1 || messages[0].Text != "" || len(messages[0].Attachments) != 1 || messages[0].Attachments[0].ID != delegated.ID {
		t.Fatal(messages)
	}
	if hits, err := s.SearchMessages(ctx, "[文件] notes.md", 10); err != nil || len(hits) != 1 {
		t.Fatal(hits, err)
	}
}

func TestPresentFileTypes(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	home := t.TempDir()
	files, err := fileexec.Open(home, t.TempDir(), nil)
	sqltest.Require(t, err)
	defer files.Close()
	reg := toolspkg.New(s, nil, nil, nil, nil, nil, toolspkg.WithWorkspaceFiles(files))
	w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "发给我"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	var pic, book bytes.Buffer
	sqltest.Require(t, png.Encode(&pic, image.NewGray(image.Rect(0, 0, 1, 1))))
	z := zip.NewWriter(&book)
	_, err = z.Create("xl/workbook.xml")
	sqltest.Require(t, err)
	sqltest.Require(t, z.Close())
	api := server.New(s, server.Config{})
	var ids []string
	for i, tc := range []struct {
		data      []byte
		kind, tag string
	}{
		{pic.Bytes(), "image/png", "image"}, {videoFixture(t), "video/mp4", "video"}, {silentWAV(), "audio/wav", "audio"},
		{[]byte("%PDF-1.7\n"), "application/pdf", "file"}, {[]byte("hello"), "text/plain", "file"},
		{[]byte("<html><script>1</script></html>"), "text/html", "file"}, {[]byte("<svg onload='alert(1)'/>"), "image/svg+xml", "file"},
		{book.Bytes(), "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet", "file"},
		{[]byte{0, 0, 1}, "application/octet-stream", "file"}, {[]byte("ID3\x00"), "application/octet-stream", "file"},
	} {
		path := filepath.Join(home, "renamed.mp3")
		sqltest.Require(t, os.WriteFile(path, tc.data, 0600))
		raw := sqltest.Invoke(reg, ctx, w, tool.Call{ToolCall: llm.ToolCall{ID: fmt.Sprint(i), Name: artifactsdata.Present, Arguments: `{"path":"renamed.mp3"}`}})
		var got artifactsdata.Receipt
		sqltest.Require(t, json.Unmarshal([]byte(raw), &got))
		if got.ID == "" || got.Name != "renamed.mp3" || got.MediaType != tc.kind || got.Size != len(tc.data) || artifactsdata.CardKind(got.MediaType) != tc.tag || strings.Contains(raw, "embed_token") {
			t.Fatalf("%d: %s", i, raw)
		}
		ids = append(ids, got.ID)
		sqltest.Require(t, os.Remove(path))
		req := httptest.NewRequest("GET", "http://localhost/api/v1/sessions/"+session.ID+"/artifacts/"+got.ID+"/content", nil)
		r := httptest.NewRecorder()
		api.ServeHTTP(r, req)
		if r.Code != 200 || !bytes.Equal(tc.data, r.Body.Bytes()) || !strings.Contains(r.Header().Get("Content-Security-Policy"), "sandbox") {
			t.Fatal(i, r.Code)
		}
		if tc.kind == "text/html" && !strings.HasPrefix(r.Header().Get("Content-Type"), "text/plain") || tc.kind == "image/svg+xml" && !strings.HasPrefix(r.Header().Get("Content-Disposition"), "attachment") {
			t.Fatal(r.Header())
		}
	}
	sqltest.Require(t, s.Finish(ctx, w, "", ""))
	list, err := s.Messages(ctx, session.ID, 50)
	sqltest.Require(t, err)
	if len(list) != len(ids)+1 {
		t.Fatal(list)
	}
	for i, m := range list[1:] {
		if m.Role != "assistant" || m.Text != "" || len(m.Attachments) != 1 || m.Attachments[0].ID != ids[i] {
			t.Fatal(m)
		}
	}
}

func TestHeldMediaAndPresentationRecovery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "草稿"})
	sqltest.Require(t, err)
	claim := func(session string) workdata.Work {
		w, err := s.Submit(ctx, workdata.Submission{SessionID: session, Text: "做一份"})
		sqltest.Require(t, err)
		return sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	}
	w := claim(session.ID)
	img := &captureImages{data: avatarRaster(t, 3), protocol: "image_generation"}
	speech := &fakeSpeech{}
	videos := 0
	clip := videoFixture(t)
	video := motionProvider{run: func(context.Context, media.VideoRequest) (media.GeneratedVideo, error) {
		videos++
		return media.GeneratedVideo{Content: clip}, nil
	}}
	reg := toolspkg.New(s, nil, nil, nil, nil, nil, toolspkg.WithWorkspaceFiles(sqltest.Workspace(t)), toolspkg.WithImageGenerator(img), toolspkg.WithSpeechGenerator(speech), toolspkg.WithVideoGenerator(video))
	var receipts []artifactsdata.Receipt
	for i, tc := range []struct{ name, args string }{
		{artifactsdata.GenerateArtifactImage, `{"path":"draft.png","prompt":"blue","present_now":false}`},
		{artifactsdata.GenerateArtifactVideo, `{"path":"draft.mp4","prompt":"blue","present_now":false}`},
		{artifactsdata.GenerateSpeech, `{"text":"早上好","present_now":false}`},
	} {
		call := tool.Call{ToolCall: llm.ToolCall{ID: fmt.Sprint(i), Name: tc.name, Arguments: tc.args}, Step: 1}
		raw := sqltest.Invoke(reg, ctx, w, call)
		var receipt artifactsdata.Receipt
		sqltest.Require(t, json.Unmarshal([]byte(raw), &receipt))
		if receipt.ID == "" || strings.Contains(raw, "embed_token") {
			t.Fatal(raw)
		}
		receipts = append(receipts, receipt)
		got, found, err := reg.RecoverInterruptedEffect(ctx, w, call)
		sqltest.Require(t, err)
		if !found || got != raw {
			t.Fatal("lost generation receipt", got, raw)
		}
	}
	if available, err := s.HasArtifactReply(ctx, w); err != nil || available {
		t.Fatal(available, err)
	}
	sqltest.Require(t, s.Finish(ctx, w, "稍后选。", ""))
	list, err := s.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(list) != 2 || len(list[1].Attachments) != 0 || len(img.requests) != 1 || len(speech.texts) != 1 || videos != 1 {
		t.Fatal(list)
	}
	foreign, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "其他"})
	sqltest.Require(t, err)
	present := func(id, args string) tool.Call {
		return tool.Call{ToolCall: llm.ToolCall{ID: id, Name: artifactsdata.Present, Arguments: args}, Step: 2}
	}
	other := claim(foreign.ID)
	args := fmt.Sprintf(`{"artifact_id":%q}`, receipts[0].ID)
	if got := sqltest.Invoke(reg, ctx, other, present("foreign", args)); !strings.Contains(got, `"error"`) {
		t.Fatal(got)
	}
	sqltest.Require(t, s.Finish(ctx, other, "完成", ""))
	w = claim(session.ID)
	sqltest.Require(t, s.DeleteArtifact(ctx, session.ID, receipts[1].ID))
	for i, a := range []string{"{}", `{"path":"x","artifact_id":"y"}`, `{"name":"q","artifact_id":"y"}`, fmt.Sprintf(`{"artifact_id":%q}`, receipts[1].ID)} {
		if got := sqltest.Invoke(reg, ctx, w, present(fmt.Sprintf("bad%d", i), a)); !strings.Contains(got, `"error"`) {
			t.Fatal(got)
		}
	}
	call := present("send", args)
	sent := sqltest.Invoke(reg, ctx, w, call)
	if !strings.Contains(sent, receipts[0].ID) {
		t.Fatal(sent)
	}
	// Reopen through a new connection pool, recover the committed effect
	// without a runtime receipt, then retry with both the same and a new call ID.
	reopened, err := sqlite.Open(ctx, os.Getenv("SPROUT_TEST_DATABASE_PATH"), policies.New())
	sqltest.Require(t, err)
	defer reopened.Close()
	reopened.Files = s.Files
	reg = toolspkg.New(reopened, nil, nil, nil, nil, nil, toolspkg.WithImageGenerator(img))
	got, ok, err := reg.RecoverInterruptedEffect(ctx, w, call)
	sqltest.Require(t, err)
	if !ok || got != sent || sqltest.Invoke(reg, ctx, w, call) != sent || sqltest.Invoke(reg, ctx, w, present("again", args)) != sent {
		t.Fatal(got, sent)
	}
	sqltest.Require(t, reopened.Finish(ctx, w, "", ""))
	list, err = reopened.Messages(ctx, session.ID, 20)
	sqltest.Require(t, err)
	if len(list) != 4 || list[3].Text != "" || len(list[3].Attachments) != 1 || list[3].Attachments[0].ID != receipts[0].ID {
		t.Fatal(list)
	}
	sqltest.Require(t, reopened.DeleteSession(ctx, session.ID))
}

func TestDelegatedFilesStayPrivateWhenSilent(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "整理"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	child, err := sqltest.SubmitDelegation(s, ctx, w, workdata.Submission{ID: record.NewID(), SessionID: session.ID, ParentID: w.ID, Kind: "subagent", Text: "草稿"})
	sqltest.Require(t, err)
	child = sqltest.ClaimDelegationFixture(t, s, ctx, child.ID)
	sqltest.Require(t, s.Finish(ctx, w, "开始。", ""))
	_, err = s.WriteArtifact(ctx, child, artifactsdata.ArtifactWrite{Key: "draft", Signature: common.SHA256Hex([]byte("draft")), Path: "draft.txt", Content: []byte("private"), MediaType: "text/plain", PresentNow: true})
	sqltest.Require(t, err)
	sqltest.Require(t, s.Finish(ctx, child, "完成。", ""))
	delivery := sqltest.ClaimDelegationFixture(t, s, ctx, sqltest.AssertDelegationCount(t, s, ctx, w.ID, 1).ID)
	sqltest.Require(t, s.Finish(ctx, delivery, "", ""))
	list, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(list) != 2 || list[1].Text != "开始。" {
		t.Fatal(list)
	}
}

func TestCardReferencesAndPendingFiles(t *testing.T) {
	s, ctx := sqltest.Database(t)
	payload := []byte("same bytes")
	sum := sha256.Sum256(payload)
	const kind = "text/plain"
	var sessions []string
	var first artifactsdata.Artifact
	for i := 0; i < 2; i++ {
		session, err := s.CreateSession(ctx, chatdata.SessionInput{Kind: chatdata.SessionSideChat, Title: "副本"})
		sqltest.Require(t, err)
		sessions = append(sessions, session.ID)
		w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "发文件"})
		sqltest.Require(t, err)
		w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
		card, err := s.WriteArtifact(ctx, w, artifactsdata.ArtifactWrite{Key: w.ID + "-snapshot", Signature: common.SHA256Hex([]byte("snapshot")), Path: "snapshot.txt", Content: payload, MediaType: kind, File: true, PresentNow: true})
		sqltest.Require(t, err)
		if i == 0 {
			first = card
		}
		notes, err := s.WriteArtifact(ctx, w, artifactsdata.ArtifactWrite{Key: w.ID + "-notes", Signature: common.SHA256Hex([]byte("notes")), Path: "notes.txt", Content: payload, MediaType: kind})
		sqltest.Require(t, err)
		if i == 0 {
			_, err = s.PresentArtifact(ctx, w, notes.ID)
			sqltest.Require(t, err)
		}
		sqltest.Require(t, s.Finish(ctx, w, "好了", ""))
		messages, err := s.Messages(ctx, session.ID, 10)
		sqltest.Require(t, err)
		if len(messages) != 4 || len(messages[1].Attachments) != 1 || messages[1].Attachments[0].ID != card.ID {
			t.Fatal(messages)
		}
		text, file := messages[2], messages[3]
		if i == 0 {
			text, file = file, text
		}
		if text.Text != "好了" || len(text.Attachments) != 0 || len(file.Attachments) != 1 || file.Attachments[0].ID != notes.ID {
			t.Fatal(messages)
		}
	}
	sqltest.Require(t, s.DeleteArtifact(ctx, sessions[0], first.ID))
	file, err := s.Files.Open(kind, sum[:], len(payload))
	sqltest.Require(t, err)
	sqltest.Require(t, file.Close())
	sqltest.Require(t, s.DeleteSession(ctx, sessions[1]))
	file, err = s.Files.Open(kind, sum[:], len(payload))
	sqltest.Require(t, err)
	sqltest.Require(t, file.Close())
}

func TestRecoverPendingVideoDelivery(t *testing.T) {
	s, ctx := sqltest.Database(t)
	session, err := s.EnsurePrimarySession(ctx)
	sqltest.Require(t, err)
	w, err := s.Submit(ctx, workdata.Submission{SessionID: session.ID, Text: "做视频"})
	sqltest.Require(t, err)
	w = sqltest.ClaimDelegationFixture(t, s, ctx, w.ID)
	clip := videoFixture(t)
	posts, polls := 0, 0
	video := motionProvider{run: func(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
		if in.TaskID == "" {
			posts++
			sqltest.Require(t, in.Submitted(ctx, "remote-task"))
			return media.GeneratedVideo{}, media.ErrVideoTimeout
		}
		if in.TaskID != "remote-task" {
			t.Fatal(in.TaskID)
		}
		polls++
		return media.GeneratedVideo{Content: clip}, nil
	}}
	reg := toolspkg.New(s, nil, nil, nil, nil, nil, toolspkg.WithWorkspaceFiles(sqltest.Workspace(t)), toolspkg.WithVideoGenerator(video))
	for _, hold := range []bool{true, false} {
		id := fmt.Sprint(hold)
		call := tool.Call{ToolCall: llm.ToolCall{ID: id, Name: artifactsdata.GenerateArtifactVideo, Arguments: fmt.Sprintf(`{"path":"%s.mp4","prompt":"clip","present_now":%t}`, id, !hold)}}
		if got := sqltest.Invoke(reg, ctx, w, call); !strings.Contains(got, `"error"`) {
			t.Fatal(got)
		}
		for range 2 {
			got, ok, err := reg.RecoverInterruptedEffect(ctx, w, call)
			sqltest.Require(t, err)
			if !ok || !strings.Contains(got, `"artifact_id"`) {
				t.Fatal(got)
			}
		}
	}
	sqltest.Require(t, s.Finish(ctx, w, "", ""))
	list, err := s.Messages(ctx, session.ID, 10)
	sqltest.Require(t, err)
	if len(list) != 2 || len(list[1].Attachments) != 1 || list[1].Attachments[0].Name != "false.mp4" || posts != 2 || polls != 2 {
		t.Fatal(list, posts, polls)
	}
}
