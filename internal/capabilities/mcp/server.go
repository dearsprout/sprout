// Package mcp binds a reviewed server configuration to one isolated session.
package mcp

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/dearsprout/sprout/internal/runtime/llm"
	"github.com/dearsprout/sprout/internal/runtime/tool"
	"gopkg.in/yaml.v3"
	"strings"
)

type ServerConfig struct {
	ID      string
	Command string
	Args    []string
	Digest  string `yaml:"-"`
}

func Parse(raw []byte) (ServerConfig, error) {
	var c ServerConfig
	d := yaml.NewDecoder(strings.NewReader(string(raw)))
	d.KnownFields(true)
	if err := d.Decode(&c); err != nil {
		return c, err
	}
	if c.ID == "" || strings.TrimSpace(c.Command) == "" {
		return c, errors.New("incomplete server configuration")
	}
	c.Digest = fmt.Sprintf("%x", sha256.Sum256(raw))
	return c, nil
}

type Session interface {
	List(context.Context) ([]llm.Tool, error)
	Call(context.Context, string, json.RawMessage) (string, error)
	Close() error
}
type Dial func(context.Context, ServerConfig, []string) (Session, error)
type Granted func(context.Context, string, string) bool

func Register(ctx context.Context, r *tool.Registry, c ServerConfig, granted Granted, dial Dial) (Session, error) {
	if c.Digest == "" || granted == nil || !granted(ctx, c.ID, c.Digest) {
		return nil, errors.New("server approval required")
	}
	session, err := dial(ctx, c, []string{})
	if err != nil {
		return nil, err
	}
	tools, err := session.List(ctx)
	if err != nil {
		session.Close()
		return nil, err
	}
	var defs []tool.Definition
	for _, spec := range tools {
		name := spec.Name
		spec.Name = "mcp." + c.ID + "." + name
		defs = append(defs, tool.Definition{Tool: spec, External: true, Version: c.Digest, Visible: func(ctx context.Context, _ tool.Scope) bool { return granted(ctx, c.ID, c.Digest) }, Handler: func(ctx context.Context, a tool.Action) (tool.Result, error) {
			if !granted(ctx, c.ID, c.Digest) {
				return tool.Result{}, errors.New("server grant revoked")
			}
			text, err := session.Call(ctx, name, json.RawMessage(a.Arguments))
			return tool.Result{Text: text}, err
		}})
	}
	if err = r.RegisterAll(defs); err != nil {
		session.Close()
		return nil, err
	}
	return session, nil
}
