package connector

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"time"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/connector/internal/guard"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
)

const verificationCodeGuard = "verification_codes"

func validateResponseGuard(path string) error {
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) {
		return errors.New("reference response guard requires an absolute executable path")
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0111 == 0 {
		return errors.New("reference response guard is not executable")
	}
	return nil
}

func (b *packageBinding) responsePolicy(method ManifestMethod) (string, error) {
	if len(method.DataClasses) != 0 && b.gateway == nil {
		return "", connectorcontract.ErrResponsePolicyUnavailable
	}
	switch method.ResponseGuard {
	case "", "disabled":
		return "", nil
	case verificationCodeGuard:
		if b.responseGuard != "" {
			return "verification_codes:local_guard_v1", nil
		}
	}
	return "", connectorcontract.ErrResponsePolicyUnavailable
}

func (b *packageBinding) protectResult(ctx context.Context, input packageCommand, raw json.RawMessage) (json.RawMessage, error) {
	method := b.pkg.Methods[input.Method]
	profile, err := b.responsePolicy(method)
	if err != nil {
		return nil, connectorcontract.ErrResponseWithheld
	}
	if profile == "" {
		return raw, nil
	}
	raw, err = runResponseGuard(ctx, b.responseGuard, input, raw)
	if err != nil {
		return nil, connectorcontract.ErrResponseWithheld
	}
	contains, err := guard.DetectCredential(raw, "")
	if err != nil || contains {
		return nil, connectorcontract.ErrResponseWithheld
	}
	return raw, nil
}

func runResponseGuard(ctx context.Context, executable string, input packageCommand, raw json.RawMessage) (json.RawMessage, error) {
	if len(raw) == 0 || len(raw) > maxConnectorOutput || !utf8.Valid(raw) || !json.Valid(raw) {
		return nil, connectorcontract.ErrResponseWithheld
	}
	wire, err := json.Marshal(struct {
		Version   int             `json:"version"`
		Connector string          `json:"connector"`
		Method    string          `json:"method"`
		Guard     string          `json:"guard"`
		Result    json.RawMessage `json:"result"`
	}{1, input.Connector, input.Method, verificationCodeGuard, raw})
	if err != nil {
		return nil, connectorcontract.ErrResponseWithheld
	}
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, executable)
	cmd.Dir = filepath.Dir(executable)
	// The guard receives only this result on stdin. Do not inherit service,
	// connector or model credentials. Stderr and child errors are secret-bearing.
	cmd.Env = []string{"PATH=/usr/local/bin:/usr/bin:/bin", "LANG=C.UTF-8"}
	cmd.Stdin = bytes.NewReader(wire)
	cmd.WaitDelay = time.Second
	var output limitedConnectorOutput
	cmd.Stdout = &output
	if err := cmd.Run(); err != nil || !utf8.Valid(output.Bytes()) {
		return nil, connectorcontract.ErrResponseWithheld
	}
	var reply struct {
		Decision string          `json:"decision"`
		Result   json.RawMessage `json:"result"`
	}
	decoder := json.NewDecoder(&output)
	decoder.DisallowUnknownFields()
	var trailing json.RawMessage
	if decoder.Decode(&reply) != nil || !errors.Is(decoder.Decode(&trailing), io.EOF) ||
		reply.Decision != "release" || len(reply.Result) == 0 || bytes.Equal(reply.Result, []byte("null")) {
		return nil, connectorcontract.ErrResponseWithheld
	}
	return reply.Result, nil
}

func (b *packageBinding) withheldOutcome(input packageCommand, err error) error {
	if !errors.Is(err, connectorcontract.ErrResponseWithheld) {
		return err
	}
	if b.pkg.Methods[input.Method].Section == "read" {
		return connectorcontract.ErrResponseWithheld
	}
	return errors.Join(connectorcontract.ErrResponseWithheld, connectorcontract.ErrInvocationUnknown)
}
