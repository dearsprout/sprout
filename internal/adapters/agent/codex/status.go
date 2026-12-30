package codex

import (
	"context"
	"slices"

	"github.com/dearsprout/sprout/internal/runtime/engine/external"
)

func (p *process) accountType(ctx context.Context) (string, error) {
	var r struct{ Account struct{ Type string } }
	err := p.call(ctx, "account/read", object{"refreshToken": false}, &r)
	return r.Account.Type, err
}

func (p *process) models(ctx context.Context) ([]external.Model, error) {
	var result []external.Model
	args := object{"limit": 100}
	for page := 0; page < 100; page++ {
		var r struct {
			Data []struct {
				ID, Model, DisplayName    string
				IsDefault                 bool
				InputModalities           []string
				SupportedReasoningEfforts []struct{ ReasoningEffort string }
			}
			NextCursor string
		}
		if err := p.call(ctx, "model/list", args, &r); err != nil {
			return nil, err
		}
		for _, m := range r.Data {
			id := m.Model
			if id == "" {
				id = m.ID
			}
			model := external.Model{ID: id, Default: m.IsDefault, Efforts: []string{}, Name: m.DisplayName, ImageInput: slices.Contains(m.InputModalities, "image")}
			for _, v := range m.SupportedReasoningEfforts {
				model.Efforts = append(model.Efforts, v.ReasoningEffort)
			}
			result = append(result, model)
		}
		if r.NextCursor == "" {
			return result, nil
		}
		args["cursor"] = r.NextCursor
	}
	return nil, external.Other
}

// Inspect never initiates a login or a turn. Quota lookup is opt-in because
// it may contact the account service and is not available on every plan.
func (d Driver) Inspect(ctx context.Context, quota bool) (external.Status, error) {
	path, err := executable(d.Path)
	if err != nil {
		return external.Status{}, err
	}
	status := external.Status{Path: path}
	p, err := d.start(ctx, "", "")
	if err != nil {
		return status, err
	}
	defer p.Close()
	status.Version = p.version
	kind, err := p.accountType(ctx)
	status.LoggedIn = kind != ""
	if err != nil || !status.LoggedIn {
		return status, err
	}
	status.Models, err = p.models(ctx)
	if err == nil && kind == "chatgpt" {
		var caps struct{ ImageGeneration bool }
		// A failed image probe must not hide the text directory.
		status.ImageProbeFailed = p.call(ctx, "modelProvider/capabilities/read", object{}, &caps) != nil
		status.ImageGeneration = !status.ImageProbeFailed && caps.ImageGeneration && slices.ContainsFunc(status.Models, imageModel)
	}
	if err != nil || !quota {
		return status, err
	}
	var r struct{ RateLimits *external.RateLimits }
	err = p.call(ctx, "account/rateLimits/read", object{}, &r)
	status.Limits = r.RateLimits
	return status, err
}
