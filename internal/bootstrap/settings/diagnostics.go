package settings

import (
	"context"
	"errors"
	"os"
	"path/filepath"

	documentread "github.com/dearsprout/sprout/internal/adapters/document/read"
	inference "github.com/dearsprout/sprout/internal/adapters/model"
	common "github.com/dearsprout/sprout/internal/adapters/sqlite/common"
	"github.com/dearsprout/sprout/internal/bootstrap/service"
	"github.com/dearsprout/sprout/internal/features/modelsettings"
	prompt "github.com/dearsprout/sprout/internal/features/prompts"
	runagent "github.com/dearsprout/sprout/internal/runtime/agent"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	documentcontract "github.com/dearsprout/sprout/internal/shared/document"
	"github.com/dearsprout/sprout/internal/transport/cli/control"
)

func ModelConfiguration(cfg Options) error {
	if cfg.ResolveRole("main").External() {
		return nil
	}
	if cfg.Model.Endpoint == "" || cfg.Model.APIKey == "" && !modelsettings.LocalText(cfg.ModelProviders[cfg.BuiltinRole("main").Provider].Protocol, cfg.Model.Endpoint) || len(cfg.Model.ModelIDs()) == 0 {
		return errors.New("model endpoint, key and model are required")
	}
	return nil
}
func Diagnose(ctx context.Context, cfg Options, probe bool) ([]control.Diagnostic, error) {
	checks := []control.Diagnostic{}
	failed := false
	check := func(name string, err error) {
		d := control.Diagnostic{Name: name, OK: err == nil}
		if err != nil {
			failed = true
			d.Detail = err.Error()
		}
		checks = append(checks, d)
	}
	check("home", service.ValidateHome(cfg.Home))
	info, e := os.Stat(cfg.WorkspaceDir)
	if e == nil && !info.IsDir() {
		e = errors.New("expected directory")
	}
	check("workspace", e)
	check("database", common.CheckFile(ctx, cfg.DatabasePath))
	if err := documentread.Available(); errors.Is(err, documentcontract.ErrNotIncluded) {
		checks = append(checks, control.Diagnostic{Name: "documentReader", Detail: "未内置文档读取程序，无法读取 PDF、办公文档和电子书"})
	} else {
		check("documentReader", err)
	}
	_, e = prompt.Open(filepath.Join(cfg.Home, "overrides", "prompts"))
	check("prompts", e)
	modelErr := ModelConfiguration(cfg)
	check("modelConfiguration", modelErr)
	if probe && cfg.ResolveRole("main").External() {
		role := cfg.ResolveRole("main")
		routes, err := BuildModelRoutes(cfg)
		if err == nil {
			for _, d := range routes.Settings.RuntimeSources {
				if d.Name == role.Runtime {
					var model modelsettings.RuntimeModel
					model, err = d.Probe(ctx, role.Model, false).Find(role.Model)
					if err == nil {
						err = model.Check(string(role.Thinking))
					}
					break
				}
			}
		}
		check("modelProbe", err)
	} else if probe && modelErr == nil {
		// Fixed diagnostic input has no user content and is never persisted as a work.
		_, e = inference.New(cfg.Model).Complete(ctx, llm.Request{Model: cfg.Model.Model, Thinking: effectiveBuiltin(cfg, "main").Thinking, Messages: runagent.Messages([]runagent.Item{runagent.Text("user", "Reply with OK.")})}, nil)
		if e != nil {
			e = errors.New("model probe failed; check provider availability and credentials")
		}
		check("modelProbe", e)
	}
	if failed {
		return checks, errors.New("one or more diagnostics failed")
	}
	return checks, nil
}
