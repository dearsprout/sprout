package http

import (
	"context"
	"net/http"

	"github.com/dearsprout/sprout/internal/features/modelsettings"
	"github.com/dearsprout/sprout/internal/features/voice/catalog"
	voiceapi "github.com/dearsprout/sprout/internal/features/voice/contract"
)

type audioPort interface {
	CancelWork(context.Context, string) error
}

type audioRoutes struct {
	incoming voiceapi.IncomingAPI
	*httpCore
	store               audioPort
	messageInstallation func(w http.ResponseWriter, r *http.Request) (string, bool)
	modelSettings       modelsettings.SettingsService
	voices              catalog.VoiceService
}

func (a *audioRoutes) register(mux *http.ServeMux, voice VoiceCalls, speech SpeechProvider, asr Transcriber, choice func() ASRSelection) {
	if a.voices != nil {
		a.registerVoices(mux)
	}
	a.registerVoice(mux, voice)

	a.registerSpeech(mux, speech, asr, choice)
}
