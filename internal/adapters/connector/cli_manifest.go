package connector

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dearsprout/sprout/internal/adapters/connector/cli"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	"gopkg.in/yaml.v3"
)

type cliManifest struct {
	packageManifest `yaml:",inline"`
	Sprout          cliOptions `yaml:"sprout"`
}

// Keep the YAML declaration types with the catalog. Strict decoding reports
// their qualified names in validation errors.
type cliOptions cli.Options

type cliInstall struct {
	Name      string                `yaml:"name"`
	Version   string                `yaml:"version"`
	Platforms map[string]cliArchive `yaml:"platforms"`
}

type cliArchive cli.Archive

func parseCLI(f cli.Files, id string) (Package, cli.Options, error) {
	var d packageDescriptor
	var m cliManifest
	opts := (*cli.Options)(&m.Sprout)
	var pkg Package
	for _, item := range []struct {
		name string
		data []byte
		out  any
	}{{"connector.yaml", f.Descriptor, &d}, {"manifest.yaml", f.Manifest, &m}} {
		dec := yaml.NewDecoder(bytes.NewReader(item.data))
		dec.KnownFields(true)
		if err := dec.Decode(item.out); err != nil {
			return pkg, *opts, fmt.Errorf("%s: %w", item.name, err)
		}
		if dec.Decode(new(yaml.Node)) != io.EOF {
			return pkg, *opts, fmt.Errorf("%s 只允许一份 YAML", item.name)
		}
	}
	if d.ID != id || d.Auth.Authorize != "cli" || d.RequireAuth != nil && !*d.RequireAuth || d.Sync != nil || len(d.Features) != 0 || len(d.Title) > 100 || len(d.Description) > 512 || strings.ContainsFunc(d.Title+d.Description, unicode.IsControl) {
		return pkg, *opts, errors.New("connector.yaml 需要同名 id、简短标题和描述、auth.authorize: cli，不支持同步或附加文件")
	}
	if m.CLI.Binary == "" || m.CLI.Service != "" || m.Auth.Kind != 0 || m.MultiAccount.Backend != "" || len(m.DataClasses) > 0 || m.Metadata.VisibleInSettings != nil {
		return pkg, *opts, errors.New("manifest.yaml 需要 cli.binary，仅支持单账号 CLI，登录规则放在 sprout.login")
	}
	if !utf8.Valid(f.Manual) || bytes.IndexByte(f.Manual, 0) >= 0 || len(bytes.TrimSpace(f.Manual)) == 0 {
		return pkg, *opts, errors.New("CONNECTOR.md 需要非空 UTF-8 正文")
	}
	if f.Icon != nil && !manifest.ValidPNG(f.Icon) {
		return pkg, *opts, errors.New("icon.png 需要边长 96 至 1024 的正方形 PNG")
	}
	if install := m.CLI.Install; install != nil {
		if !f.Builtin {
			return pkg, *opts, cli.ErrExternalInstall
		}
		spec := cli.Install{Name: install.Name, Version: install.Version, Platforms: make(map[string]cli.Archive, len(install.Platforms))}
		for platform, a := range install.Platforms {
			spec.Platforms[platform] = cli.Archive(a)
		}
		if err := opts.SetInstall(m.CLI.Binary, &spec); err != nil {
			return pkg, *opts, err
		}
	}
	pkg, err := assemblePackage("", d, &m.packageManifest)
	if err != nil {
		return pkg, *opts, err
	}
	for i, method := range pkg.Definition.Methods {
		rule := pkg.Methods[method.ID]
		if len(rule.RequiredScopes) > 0 || rule.ResponseGuard != "" || rule.ApprovalPolicy != "" || strings.ContainsFunc(method.Name, unicode.IsControl) || len(method.Name) > 180 {
			return pkg, *opts, fmt.Errorf("方法 %s 仅支持简短 label 和 default", method.ID)
		}
		rule.BackgroundRead = strings.HasSuffix(method.ID, ".read")
		pkg.Methods[method.ID] = rule
		pkg.Definition.Methods[i] = rule.Method
	}
	err = opts.Validate(pkg.Commands, pkg.Definition.Methods)
	return pkg, *opts, err
}
