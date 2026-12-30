package http

import (
	"context"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	stickerdata "github.com/dearsprout/sprout/internal/features/stickers/contract"
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"
	workdata "github.com/dearsprout/sprout/internal/features/work/contract"
)

type ASRSelection struct {
	Provider    string
	Transcriber Transcriber
	Local       *SpeechProgress
}

type SpeechProgress struct {
	State           string `json:"state"`
	DownloadedBytes int64  `json:"downloadedBytes"`
	TotalBytes      int64  `json:"totalBytes"`
	Reason          string `json:"reason,omitempty"`
}

type SpeechProvider interface {
	Available() bool
	Synthesize(context.Context, string) ([]byte, error)
}
type speechStore interface {
	CheckVoiceSession(context.Context, string) error
	SpeechReply(context.Context, string, string) (workdata.Work, error)
}

func (a *audioRoutes) registerSpeech(mux *http.ServeMux, p SpeechProvider, staticASR Transcriber,
	chooseASR func() ASRSelection) {
	s, ok := a.store.(speechStore)
	slots := make(chan struct{}, 2)
	available := func() bool { return ok && p != nil && p.Available() }
	if chooseASR == nil {
		chooseASR = func() ASRSelection { return ASRSelection{Transcriber: staticASR} }
	}
	canTranscribe := func(asr Transcriber) bool { return ok && asr != nil }
	unavailable := func(w http.ResponseWriter, choice ASRSelection) bool {
		p := choice.Local
		if choice.Transcriber != nil || p == nil {
			return false
		}
		w.Header().Set("Cache-Control", "no-store")
		code, message := "local_speech_preparing", "本机听写正在准备"
		if p.State == data.Failed || p.State == data.Unsupported {
			code, message = "local_speech_"+p.State, p.Reason
		}
		if message == "" {
			message = errorText(code)
		}
		writeJSON(w, 503, HTTPError{Code: code, Error: message, LocalSpeech: p})
		return true
	}
	guard := func(w http.ResponseWriter, r *http.Request, enabled bool) bool {
		w.Header().Set("Cache-Control", "no-store")
		if !enabled {
			writeError(w, 503, "speech is unavailable")
			return false
		}
		if !validID(w, r.PathValue("id")) {
			return false
		}
		if e := s.CheckVoiceSession(r.Context(), r.PathValue("id")); e != nil {
			a.fail(w, r, e)
			return false
		}
		return true
	}
	acquire := func(w http.ResponseWriter) bool {
		select {
		case slots <- struct{}{}:
			return true
		default:
			w.Header().Set("Retry-After", "2")
			writeError(w, 503, "capacity")
			return false
		}
	}
	mux.HandleFunc("GET /api/v1/speech/capabilities", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		choice := chooseASR()
		provider, asr := choice.Provider, choice.Transcriber
		writeJSON(w, 200, map[string]any{"available": available(), "inputEncoding": "pcm_s16le", "inputSampleRate": 16000, "outputSampleRate": 24000, "channels": 1, "maxInputBytes": contract.MaxInput, "conversation": "session",
			"localSpeech": choice.Local, "transcriptionAvailable": canTranscribe(asr), "streamingTranscriptionAvailable": canTranscribe(asr) && asr.Streaming(),
			"transcriptionProvider": provider, "transcriptionModel": selectedTranscriptModel(asr), "transcriptionProtocol": contract.ASRProtocol, "maxTranscriptionChunkBytes": contract.MaxASRChunk})
	})
	mux.HandleFunc("POST /api/v1/sessions/{id}/speech/transcriptions", func(w http.ResponseWriter, r *http.Request) {
		choice := chooseASR()
		provider, asr := choice.Provider, choice.Transcriber
		if unavailable(w, choice) || !guard(w, r, canTranscribe(asr)) {
			return
		}
		if r.Header.Get("Content-Type") != "application/octet-stream" {
			writeError(w, 415, "expected 16kHz mono PCM16LE")
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 80*time.Second)
		defer cancel()
		if provider == data.LocalProvider {
			select {
			case slots <- struct{}{}:
			case <-ctx.Done():
				writeError(w, 503, "capacity")
				return
			}
		} else if !acquire(w) {
			return
		}
		defer func() { <-slots }()
		raw, e := io.ReadAll(http.MaxBytesReader(w, r.Body, contract.MaxInput))
		if e != nil {
			writeError(w, 413, "audio too large")
			return
		}
		if len(raw) < 3200 || len(raw)%2 != 0 {
			writeError(w, 400, "invalid audio length")
			return
		}
		var text string
		text, e = asr.Transcribe(ctx, raw)
		if e != nil {
			writeError(w, 502, "speech recognition failed")
			return
		}
		if e = s.CheckVoiceSession(ctx, r.PathValue("id")); e != nil {
			a.fail(w, r, e)
			return
		}
		writeJSON(w, 200, map[string]any{"text": text})
	})
	mux.HandleFunc("GET /api/v1/sessions/{id}/speech/transcriptions/stream", func(w http.ResponseWriter, r *http.Request) {
		choice := chooseASR()
		asr := choice.Transcriber
		if unavailable(w, choice) || !guard(w, r, canTranscribe(asr) && asr.Streaming()) || !acquire(w) {
			return
		}
		defer func() { <-slots }()
		a.serveASR(w, r, asr, s)
	})
	reply := func(w http.ResponseWriter, r *http.Request) (workdata.Work, bool) {
		if !guard(w, r, available()) {
			return workdata.Work{}, false
		}
		id := r.PathValue("turn")
		if !strings.HasPrefix(id, "voice-") || !isID(id) {
			writeError(w, 400, "invalid voice turn")
			return workdata.Work{}, false
		}
		work, e := s.SpeechReply(r.Context(), r.PathValue("id"), id)
		if e != nil {
			a.fail(w, r, e)
			return workdata.Work{}, false
		}
		if work.Kind != workdata.KindChat || work.ParentID != "" || work.Scheduled {
			writeError(w, 404, "voice turn not found")
			return workdata.Work{}, false
		}
		return work, true
	}
	mux.HandleFunc("GET /api/v1/sessions/{id}/speech/replies/{turn}", func(w http.ResponseWriter, r *http.Request) {
		work, ok := reply(w, r)
		if !ok {
			return
		}
		parts := speechParts(work.Result)
		writeJSON(w, 200, map[string]any{"id": work.ID, "state": work.State, "parts": len(parts), "waitingApproval": work.WaitingApprovalID != ""})
	})
	mux.HandleFunc("GET /api/v1/sessions/{id}/speech/replies/{turn}/audio", func(w http.ResponseWriter, r *http.Request) {
		work, ok := reply(w, r)
		if !ok {
			return
		}
		if work.State != "completed" {
			writeError(w, 409, "reply not complete")
			return
		}
		part, e := strconv.Atoi(r.URL.Query().Get("part"))
		parts := speechParts(work.Result)
		if e != nil || part < 0 || part >= len(parts) {
			writeError(w, 400, "invalid audio part")
			return
		}
		if !acquire(w) {
			return
		}
		defer func() { <-slots }()
		ctx, cancel := context.WithTimeout(r.Context(), 80*time.Second)
		defer cancel()
		pcm, e := p.Synthesize(ctx, parts[part])
		if e != nil {
			writeError(w, 502, "speech synthesis failed")
			return
		}
		// Recheck archive/cancellation after the provider call before delivering audio.
		latest, ok := reply(w, r)
		if !ok {
			return
		}
		if latest.State != "completed" {
			writeError(w, 409, "reply changed")
			return
		}
		w.Header().Set("Content-Type", "application/octet-stream")
		w.Header().Set("Content-Length", strconv.Itoa(len(pcm)))
		w.Write(pcm)
	})
	mux.HandleFunc("POST /api/v1/sessions/{id}/speech/replies/{turn}/stop", func(w http.ResponseWriter, r *http.Request) {
		work, ok := reply(w, r)
		if !ok {
			return
		}
		if e := a.store.CancelWork(r.Context(), work.ID); e != nil {
			a.fail(w, r, e)
			return
		}
		writeJSON(w, 200, map[string]any{"stopped": true})
	})
}
func speechParts(text string) []string {
	r := []rune(strings.TrimSpace(stickerdata.PlainText(text, nil)))
	var out []string
	for len(r) > 0 {
		n := min(400, len(r))
		if n < len(r) {
			for i := n - 1; i >= n/2; i-- {
				if strings.ContainsRune("。！？\n.!?", r[i]) {
					n = i + 1
					break
				}
			}
		}
		out = append(out, string(r[:n]))
		r = r[n:]
	}
	return out
}

func selectedTranscriptModel(a Transcriber) string {
	if a == nil {
		return ""
	}
	return a.Model()
}
