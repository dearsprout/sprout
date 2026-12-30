package http

import contract "github.com/dearsprout/sprout/internal/features/voice/contract"

import (
	"context"
)

type Transcriber interface {
	Model() string
	Streaming() bool
	Open(context.Context, bool) (contract.ASRStream, error)
	Transcribe(context.Context, []byte) (string, error)
}

type VoiceCalls interface {
	Capabilities() contract.Capabilities
	Start(context.Context, string, contract.StartRequest) (contract.StartResult, bool, error)
	Get(string, string) (contract.Call, error)
	End(string, string) (contract.Call, error)
	EndBeforeStart(string, string) (contract.Call, error)
	ReserveMedia(string, string, string) (contract.Reservation, error)
}

type DocumentExporter interface {
	Export(context.Context, string, []byte) ([]byte, error)
}
