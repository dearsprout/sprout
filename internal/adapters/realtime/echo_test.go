package realtime

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func TestEchoAtPlaybackPosition(t *testing.T) {
	for _, tc := range []struct {
		reply, input string
		pos          int
		echo         bool
	}{
		{"不是权限问题，是环境里根本没有", "是环境。", 9, true},
		{"系统直接拒绝访问，请检查文件", "系统直接。", 3, true},
		{"刚才试了查具体型号，结果显示", "刚才是。", 3, true},
		{"我先查一下网络连接", "我先察", 3, true},
		{"正在处理文件上传", "正在处理文档", 5, true},
		{"试一下 API 连接", "a.P i", 6, true},
		{"请等一下我来细说停机流程", "停", 8, false},
		{"请等一下我来细说停机流程", "等一下！", 3, false},
		{"请等一下我来细说停机流程", "细说", 8, false},
		{"系统直接拒绝访问", "是有人", 3, false},
		{"系统直接拒绝访问", "系统设置", 3, false},
		{"你要我重来一次，可以先检查声音设置，然后再说一遍", "重来一次", 16, false},
		{"你要我重来一次，可以先检查声音设置，然后再说一遍", "再说一遍", 4, false},
		{"刚才试了查具体型号", "刚才是怎么回事", 3, false},
	} {
		p := playbackTrack{start: time.Now(), text: words(tc.reply)}
		p.samples = SampleRate * len(p.text) / 5
		w := p.window(p.start.Add(time.Duration(tc.pos)*200*time.Millisecond), 500*time.Millisecond)
		if got := w.matches(words(tc.input)); got != tc.echo {
			t.Errorf("%q vs %q in window %q: %v", tc.input, tc.reply, string(w.text), got)
		}
	}
}

func (f *turnFixture) play(t *testing.T) {
	t.Helper()
	f.event(t, providerEvent{Type: "response.created", Response: &providerResponse{ID: "r"}})
	f.event(t, providerEvent{Type: "response.output_audio_transcript.delta", ResponseID: "r", Delta: "系统直接拒绝访问，"})
	f.event(t, providerEvent{Type: "response.output_audio_transcript.done", ResponseID: "r", Transcript: "系统直接拒绝访问，刚才试了查具体型号。"})
	f.event(t, providerEvent{Type: "response.output_audio.delta", ResponseID: "r", samples: SampleRate * 4})
	f.playback(true)
}

func testMicFrame(marker byte) clientFrame {
	return clientFrame{Type: "input_audio_buffer.append", Audio: base64.StdEncoding.EncodeToString(bytes.Repeat([]byte{marker, marker}, 480)), samples: 480, audible: marker > 0}
}

func (f *turnFixture) hold(t *testing.T, n int, marker byte) {
	t.Helper()
	for range n {
		batch, res := f.microphone(t.Context(), testMicFrame(marker))
		if res.reason != "" || len(batch) != 0 {
			t.Fatal("released before decision", len(batch), res)
		}
	}
}

func (f *turnFixture) resolve(t *testing.T, p *echoProbe, r recognition) []clientFrame {
	t.Helper()
	batch, res := f.finishProbe(t.Context(), p, r)
	if res.reason != "" {
		t.Fatal(res)
	}
	return batch
}

func TestBargeEchoThenUserPreservesOnset(t *testing.T) {
	for _, protocol := range []string{TokenPlanAudio, DashScopeOmni} {
		t.Run(protocol, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newTurnFixture(protocol)
				f.play(t)
				f.jobs = make(chan *echoProbe, 1)
				replies := make(chan string)
				calls := make(chan []byte, 1)
				f.provider.transcribe = func(ctx context.Context, pcm []byte) (string, error) {
					calls <- pcm
					select {
					case text := <-replies:
						return text, nil
					case <-ctx.Done():
						return "", ctx.Err()
					}
				}
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				go f.listen(ctx)
				f.hold(t, 25, 3)
				for i := 0; i < 2; i++ {
					p := f.pendingProbe()
					if p == nil || !bytes.Equal(<-calls, bytes.Repeat([]byte{3}, 16000)) {
						t.Fatal("wrong ASR sample rate or capture")
					}
					if i == 0 {
						f.hold(t, 25, 3)
					} else {
						f.hold(t, 1, 7)
						f.hold(t, 12, 8)
					}
					synctest.Wait()
					if len(calls) != 0 {
						t.Fatal("overlapping ASR")
					}
					replies <- "系统直接。"
					if batch := f.resolve(t, p, <-p.result); len(batch) != 0 || len(f.up) != 0 || len(f.down) != 0 || f.interrupted != "" {
						t.Fatal("echo reached wire")
					}
				}
				f.hold(t, 12, 8)
				p := f.pendingProbe()
				if p == nil {
					t.Fatal("lost following speech")
				}
				pcm := <-calls
				if len(pcm) != 16000 || pcm[0] != 7 || pcm[640] != 8 {
					t.Fatal("first syllable missing")
				}
				f.hold(t, 8, 0)
				f.hold(t, 3, 9)
				replies <- "换个话题"
				batch := f.resolve(t, p, <-p.result)
				if len(batch) != 36 || batch[0].Audio != testMicFrame(7).Audio || batch[24].Audio != testMicFrame(8).Audio || batch[25].audible || batch[35].Audio != testMicFrame(9).Audio || len(f.up) != 1 || len(f.down) != 1 {
					t.Fatal("audio changed or interrupted twice", len(batch), len(f.up), len(f.down))
				}
				if f.audioFrame(t, true) != 1 {
					t.Fatal("continued buffering")
				}
			})
		})
	}
}

func TestBargeFailOpen(t *testing.T) {
	for _, test := range []struct {
		name, result string
		asr          recognition
	}{
		{"timeout", "timeout", recognition{text: "系统直接"}},
		{"error", "unavailable", recognition{err: errors.New("sensitive")}},
		{"short", "user", recognition{text: "系统"}},
		{"empty", "unavailable", recognition{}},
	} {
		t.Run(test.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var logs bytes.Buffer
				old := slog.Default()
				slog.SetDefault(slog.New(slog.NewJSONHandler(&logs, nil)))
				defer slog.SetDefault(old)
				f := newTurnFixture(TokenPlanAudio)
				f.observer.call.CallID = "test-call"
				f.play(t)
				f.jobs = make(chan *echoProbe, 1)
				f.hold(t, 25, 4)
				p := <-f.jobs
				f.hold(t, 4, 5)
				if test.name == "timeout" {
					time.Sleep(echoTimeout)
					<-p.ctx.Done()
				}
				batch := f.resolve(t, p, test.asr)
				if len(batch) != 29 || batch[0].Audio != testMicFrame(4).Audio || batch[28].Audio != testMicFrame(5).Audio || len(f.up) != 1 || len(f.down) != 1 {
					t.Fatal("failed to forward full capture")
				}
				if len(f.resolve(t, p, test.asr)) != 0 || len(f.up) != 1 {
					t.Fatal("late result interrupted again")
				}
				var row map[string]any
				if json.Unmarshal(logs.Bytes(), &row) != nil || row["level"] != "INFO" || row["call_id"] != "test-call" || row["result"] != test.result || row["buffer_ms"] != 500.0 || row["duration_ms"] == nil || row["chars"] == nil || strings.Contains(logs.String(), "系统") || strings.Contains(logs.String(), "sensitive") {
					t.Fatal(logs.String())
				}
			})
		})
	}
}

func TestBargeCancelInvalidatesReply(t *testing.T) {
	for _, stop := range []string{"drained", "new reply", "hangup"} {
		t.Run(stop, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				f := newTurnFixture(TokenPlanAudio)
				f.play(t)
				f.jobs = make(chan *echoProbe, 1)
				started := make(chan struct{})
				f.provider.transcribe = func(ctx context.Context, _ []byte) (string, error) {
					close(started)
					<-ctx.Done()
					return "真人", nil
				}
				go f.listen(ctx)
				for range 25 {
					f.microphone(ctx, testMicFrame(3))
				}
				<-started
				p := f.pendingProbe()
				f.event(t, providerEvent{Type: "response.done", Response: &providerResponse{ID: "r", Status: "completed"}})
				if p.ctx.Err() != nil {
					t.Fatal("response.done cancelled audible tail")
				}
				switch stop {
				case "drained":
					f.playback(false)
				case "new reply":
					f.event(t, providerEvent{Type: "response.created", Response: &providerResponse{ID: "r2"}})
				case "hangup":
					cancel()
				}
				synctest.Wait()
				if p.ctx.Err() == nil {
					t.Fatal("ASR still running")
				}
				batch, out := f.finishProbe(ctx, p, <-p.result)
				if len(batch) > 0 || out.reason != "" || len(f.up) > 0 || len(f.down) > 0 {
					t.Fatal("late ASR interrupted another turn")
				}
			})
		})
	}
}

func TestOpenAIEchoBeforeConfirmation(t *testing.T) {
	for _, early := range []bool{false, true} {
		f := newTurnFixture("openai-realtime")
		f.provider.inputTranscriptionModel = "asr"
		f.play(t)
		f.event(t, providerEvent{Type: "input_audio_buffer.speech_started", ItemID: "u"})
		if early {
			for _, part := range []string{"系", "统", "直接"} {
				f.event(t, providerEvent{Type: "conversation.item.input_audio_transcription.delta", ItemID: "u", Delta: part})
			}
		}
		f.stop(t)
		f.event(t, providerEvent{Type: "conversation.item.input_audio_transcription.completed", ItemID: "u", Transcript: "系统直接。"})
		if len(f.up) != 1 || f.up[0].Type != "conversation.item.delete" || f.up[0].ItemID != "u" || len(f.down) != 0 || f.observer.latestUser != "" || f.interrupted != "" {
			t.Fatal(f.up, f.down)
		}
	}
}

func TestLateEchoBoundOnlyToItsReply(t *testing.T) {
	for _, protocol := range []string{TokenPlanAudio, DashScopeOmni, "openai-realtime"} {
		for _, order := range []string{"before created", "after created", "after new turn"} {
			t.Run(protocol+"/"+order, func(t *testing.T) {
				f := newTurnFixture(protocol)
				f.play(t)
				if f.provider.usesQwenAudioWire() {
					f.hold(t, 24, 3)
					if f.audioFrame(t, true) != 25 {
						t.Fatal("unconfigured ASR did not fall back")
					}
				}
				f.event(t, providerEvent{Type: "input_audio_buffer.speech_started", ItemID: "u"})
				if !f.provider.usesQwenAudioWire() {
					for range 25 {
						f.audioFrame(t, true)
					}
				}
				f.stop(t)
				final := providerEvent{Type: "conversation.item.input_audio_transcription.completed", ItemID: "u", Transcript: "系统直接。"}
				if order == "before created" {
					f.event(t, final)
				}
				f.event(t, providerEvent{Type: "response.created", Response: &providerResponse{ID: "wrong"}})
				if order == "after new turn" {
					f.event(t, providerEvent{Type: "input_audio_buffer.committed", ItemID: "u2"})
					f.event(t, providerEvent{Type: "response.created", Response: &providerResponse{ID: "right"}})
				}
				f.event(t, final)
				f.event(t, providerEvent{Type: "response.output_audio_transcript.delta", ResponseID: "wrong", Delta: "不能发布"})
				hidden, wrong := f.muted["wrong"]
				_, right := f.muted["right"]
				if !wrong || right || hidden != (order == "before created") {
					t.Fatal("wrong target", f.muted)
				}
				if order == "after new turn" {
					if f.speaker() != "right" || f.observer.latestUser != "u2" {
						t.Fatal("interrupted the real user")
					}
					// The same words outside playback are a valid new input.
					f.event(t, providerEvent{Type: final.Type, ItemID: "u2", Transcript: final.Transcript})
					if e := f.bridge.events[len(f.bridge.events)-1]; e.Type != "user.final" || e.ItemID != "u2" {
						t.Fatal("new user suppressed", e)
					}
				} else if f.interrupted != "wrong" || f.observer.latestUser != "" {
					t.Fatal("echo still bound", f.interrupted, f.observer.latestUser)
				}
				for _, e := range f.bridge.events {
					if e.Type == "user.final" && e.ItemID == "u" || e.Text == "不能发布" {
						t.Fatal("echo leaked", e)
					}
				}
			})
		}
	}
}

func TestBargeRequiresPlaybackAtOnset(t *testing.T) {
	f := newTurnFixture(TokenPlanAudio)
	f.jobs = make(chan *echoProbe, 1)
	f.event(t, providerEvent{Type: "response.created", Response: &providerResponse{ID: "r"}})
	f.hold(t, 10, 3)
	f.event(t, providerEvent{Type: "response.output_audio.delta", ResponseID: "r", samples: 2 * SampleRate})
	f.event(t, providerEvent{Type: "response.output_audio_transcript.delta", ResponseID: "r", Delta: "系统直接拒绝访问"})
	f.playback(true)
	f.hold(t, 14, 3)
	if f.audioFrame(t, true) != 25 || len(f.jobs) != 0 {
		t.Fatal("checked speech that began before playback")
	}
	f.stop(t)
	f.event(t, providerEvent{Type: "conversation.item.input_audio_transcription.completed", ItemID: "u", Transcript: "系统直接。"})
	if e := f.bridge.events[len(f.bridge.events)-1]; e.Type != "user.final" {
		t.Fatal(e)
	}
}

func TestBargeLatePlaybackTranscript(t *testing.T) {
	f := newTurnFixture(TokenPlanAudio)
	f.jobs = make(chan *echoProbe, 1)
	f.event(t, providerEvent{Type: "response.created", Response: &providerResponse{ID: "r"}})
	f.event(t, providerEvent{Type: "response.output_audio.delta", ResponseID: "r", samples: SampleRate})
	f.playback(true)
	f.hold(t, 25, 3)
	p := <-f.jobs
	f.event(t, providerEvent{Type: "response.output_audio_transcript.delta", ResponseID: "r", Delta: "系统直接拒绝访问"})
	if batch := f.resolve(t, p, recognition{text: "系统直接"}); len(batch) > 0 || len(f.up) > 0 {
		t.Fatal("missed delayed transcript")
	}
}
