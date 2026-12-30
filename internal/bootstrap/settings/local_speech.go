package settings

import (
	"context"
	"reflect"
	"slices"

	"github.com/dearsprout/sprout/internal/adapters/realtime"
	"github.com/dearsprout/sprout/internal/adapters/speech"
	"github.com/dearsprout/sprout/internal/config"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	data "github.com/dearsprout/sprout/internal/features/modelsettings/contract"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	server "github.com/dearsprout/sprout/internal/transport/http"
)

func (c Options) remoteSpeech() config.ModelSelection {
	if c.Models.Speech.Provider == data.LocalProvider {
		return c.LocalSpeech.Previous
	}
	return c.Models.Speech
}

func editPreviousSpeech(raw []byte, cfg Options, provider string) ([]byte, error) {
	previous := cfg.LocalSpeech.Previous
	if provider != data.LocalProvider {
		previous = config.ModelSelection{}
	} else if old := cfg.Models.Speech; old.Provider != data.LocalProvider {
		previous = config.ModelSelection{}
		if cfg.ModelProviders[old.Provider].APIKey != "" {
			previous = old
		}
	}
	if previous == cfg.LocalSpeech.Previous {
		return raw, nil
	}
	v := map[string]string{}
	if previous.Provider != "" {
		v["provider"] = previous.Provider
		v["model"] = previous.Model
	}
	return config.EditLocalSpeech(raw, "previous", v)
}

func (m *ModelRoutes) SelectLocal() {
	if m.Local != nil {
		m.Local.Select(m.Config.Models.Speech.Provider == data.LocalProvider)
	}
}

func (m *ModelRoutes) localStatus() data.LocalSpeech {
	s := data.LocalSpeech{State: data.Unsupported, Reason: data.ErrLocalUnsupported.Error()}
	if m.Local != nil {
		s = m.Local.Status()
	}
	s.Selected = m.Config.Models.Speech.Provider == data.LocalProvider
	s.Revision = m.Config.ConfigRevision
	s.Vocabulary = append([]string{}, m.Config.LocalSpeech.Vocabulary...)
	return s
}

func (m *ModelRoutes) currentSettings() modelsettings.Configuration {
	c := m.Settings
	if m.Config.Models.Speech.Provider != data.LocalProvider {
		return c
	}
	choice := m.speechChoice()
	id := choice.Provider
	if choice.Transcriber != nil && id != data.LocalProvider {
		c.Accounts = slices.Clone(c.Accounts)
		for i, a := range c.Accounts {
			if slices.Contains(a.ProviderIDs, id) {
				c.Accounts[i].Roles = append(slices.Clone(a.Roles), data.Speech)
			}
		}
	}
	return c
}

func (m *ModelRoutes) speechChoice() server.ASRSelection {
	var choice server.ASRSelection
	if m.Config.Models.Speech.Provider == data.LocalProvider {
		if m.Local == nil {
			return choice
		}
		status, previous := m.Local.Availability()
		choice.Local = &server.SpeechProgress{State: status.State, DownloadedBytes: status.DownloadedBytes, TotalBytes: status.TotalBytes, Reason: status.Reason}
		if !status.Supported || !status.Selected {
			return choice
		}
		if status.State == data.Ready {
			choice.Provider = data.LocalProvider
			choice.Transcriber = speech.LocalASR{Local: m.Local, Name: m.AssistantName, Words: m.Config.LocalSpeech.Vocabulary}
			return choice
		}
		if !previous {
			return choice
		}
	}
	if m.ASR != nil {
		choice.Provider = m.Config.remoteSpeech().Provider
		choice.Transcriber = m.ASR
	}
	return choice
}

func (s LiveModels) SpeechChoice() server.ASRSelection {
	return s.Catalogs.Load().Routes.speechChoice()
}

func (m *ModelRoutes) CallWithSpeech() *realtime.RealtimeProvider {
	provider := m.Call
	if provider != nil && m.Config.Synthesis.Available() {
		provider = provider.WithOpeningSpeech(m.Config.Synthesis.Synthesize)
	}
	if choice := m.speechChoice(); provider != nil && choice.Transcriber != nil {
		var hold func() func()
		if choice.Provider == data.LocalProvider {
			hold = m.Local.HoldCall
		}
		return provider.WithTranscriber(choice.Transcriber.Transcribe, hold)
	}
	return provider
}

func (s LiveModels) ChangeLocalSpeech(ctx context.Context, revision int64, change data.LocalChange) (data.LocalSpeech, error) {
	if change.Vocabulary != nil {
		saved, err := s.publish(ctx, revision, func(raw []byte, _ Options) ([]byte, error) {
			return config.EditLocalSpeech(raw, "vocabulary", change.Vocabulary)
		}, func(cfg Options, routes *ModelRoutes, _ *llm.Client) error {
			next := routes.Config
			if !slices.Equal(next.LocalSpeech.Vocabulary, change.Vocabulary) || cfg.LocalSpeech.Previous != next.LocalSpeech.Previous || cfg.Models != next.Models || !reflect.DeepEqual(cfg.ModelProviders, next.ModelProviders) || !reflect.DeepEqual(cfg.Security, next.Security) {
				return recorderr.ErrConflict
			}
			return nil
		})
		if err != nil {
			return data.LocalSpeech{}, err
		}
		return saved.ReadLocal(), nil
	}
	var status data.LocalSpeech
	err := s.Catalogs.Update(func(old *assembled) (*assembled, error) {
		m := old.Routes
		f, err := lockModels(m.Config, revision)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		if _, err = f.read(); err != nil {
			return nil, err
		}
		if err = ctx.Err(); err != nil {
			return nil, err
		}
		if m.Local == nil {
			return nil, data.ErrLocalUnsupported
		}
		if change.Remove {
			err = m.Local.Remove()
		} else if change.Retry {
			if m.Local.Status().State != data.Failed || m.Config.Models.Speech.Provider != data.LocalProvider {
				return nil, modelsettings.ErrUnavailable
			}
			err = m.Local.Retry()
		} else {
			return nil, recorderr.ErrInvalid
		}
		status = m.localStatus()
		return old, err
	})
	return status, err
}
