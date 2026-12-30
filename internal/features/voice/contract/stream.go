package contract

import (
	"context"
)

type ASRStream interface {
	Append(context.Context, []byte) error
	Finish(context.Context) error
	Read(context.Context) (ASREvent, error)
	Close()
}

const MaxInput = 16000 * 2 * 30
const (
	ASRProtocol = "sprout.asr.v1"
	MaxASRChunk = 3200
)

type ASREvent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}
