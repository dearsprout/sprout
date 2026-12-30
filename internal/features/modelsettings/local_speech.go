package modelsettings

import (
	"context"

	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
)

func (s *Service) LocalSpeech() data.LocalSpeech {
	cfg := s.source.Current()
	if cfg.ReadLocal == nil {
		return data.LocalSpeech{State: data.Unsupported, Reason: data.ErrLocalUnsupported.Error(), Vocabulary: []string{}}
	}
	return cfg.ReadLocal()
}

func (s *Service) ChangeLocalSpeech(ctx context.Context, revision int64, change data.LocalChange) (data.LocalSpeech, error) {
	cfg, err := s.writable(revision)
	if err != nil {
		return data.LocalSpeech{}, err
	}
	if cfg.ReadLocal == nil || !cfg.ReadLocal().Supported {
		return data.LocalSpeech{}, data.ErrLocalUnsupported
	}
	switch {
	case change.Vocabulary != nil && !change.Retry && !change.Remove:
		change.Vocabulary = data.Vocabulary(change.Vocabulary, 32)
	case change.Vocabulary == nil && change.Retry != change.Remove:
	default:
		return data.LocalSpeech{}, recorderr.ErrInvalid
	}
	return s.source.ChangeLocalSpeech(ctx, revision, change)
}
