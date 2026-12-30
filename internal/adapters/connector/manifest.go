package connector

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"unicode"

	"github.com/dearsprout/sprout/internal/adapters/connector/cli"
	"github.com/dearsprout/sprout/internal/adapters/connector/internal/manifest"
	connectorcontract "github.com/dearsprout/sprout/internal/capabilities/connector"
	"gopkg.in/yaml.v3"
)

// Package is the local declaration of a connector. It carries no grants,
// credentials, or evidence of an installed executable.
type Package struct {
	Definition         connectorcontract.Definition
	Directory          string
	Aliases            []string
	Executable         string
	CLIService         string
	AuthMode           string // none, cli, command, or registered
	Authorize          string // Descriptor metadata, never a shell command to run.
	RequiresAuth       bool
	VisibleInSettings  bool
	ReferenceFiles     []string
	Commands           map[string]string // A present empty value is an explicit null mapping.
	Methods            map[string]ManifestMethod
	DataClassGovernors map[string]string
	Sync               *Sync
}

type ManifestMethod struct {
	connectorcontract.Method
	Section        string
	SectionLabel   string
	Permission     string
	ApprovalPolicy string
	ResponseGuard  string   `json:"-"`
	DataClasses    []string `json:"-"`
}

type packageDescriptor struct {
	ID          string   `yaml:"id"`
	Title       string   `yaml:"title"`
	Description string   `yaml:"description"`
	Aliases     []string `yaml:"aliases"`
	RequireAuth *bool    `yaml:"require_auth"`
	Auth        struct {
		Authorize string `yaml:"authorize"`
	} `yaml:"auth"`
	Features map[string]struct {
		Files []string `yaml:"files"`
	} `yaml:"features"`
	Sync *Sync `yaml:"sync"`
}

type packageManifest struct {
	Version      int       `yaml:"version"`
	Connector    string    `yaml:"connector"`
	Category     string    `yaml:"category"`
	Auth         yaml.Node `yaml:"auth"`
	MultiAccount struct {
		Backend string `yaml:"backend"`
	} `yaml:"multi_account"`
	Metadata struct {
		VisibleInSettings *bool `yaml:"visible_in_settings"`
	} `yaml:"metadata"`
	CLI struct {
		Binary  string      `yaml:"binary"`
		Install *cliInstall `yaml:"install"`
		Service string      `yaml:"service"`
	} `yaml:"cli"`
	Actions     map[string]packageSection `yaml:"actions"`
	Commands    map[string]*string        `yaml:"commands"`
	DataClasses map[string]struct {
		GovernedBy string   `yaml:"governed_by"`
		EmittedBy  []string `yaml:"emitted_by"`
	} `yaml:"data_classes"`
}

type packageSection struct {
	Default       string `yaml:"default"`
	Label         string `yaml:"label"`
	ResponseGuard string `yaml:"response_guard"`
	Methods       map[string]struct {
		Default        string   `yaml:"default"`
		Label          string   `yaml:"label"`
		RequiredScopes []string `yaml:"requires_scopes"`
		ApprovalPolicy string   `yaml:"approval_policy"`
		ResponseGuard  string   `yaml:"response_guard"`
	} `yaml:"methods"`
}

// LoadPackages loads a package directory or the immediate package
// directories within a configured root. A descriptor-only package is metadata
// for discovery. Only a v1 manifest can declare executable actions.
func LoadPackages(root string) ([]Package, error) {
	source, err := os.OpenRoot(root)
	if err != nil {
		return nil, err
	}
	defer source.Close()

	if _, err := source.Lstat("connector.yaml"); err == nil {
		pkg, err := readPackage(source)
		if err != nil {
			return nil, err
		}
		return []Package{pkg}, nil
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	if _, err := source.Lstat("manifest.yaml"); err == nil {
		return nil, errors.New("connector package is missing connector.yaml")
	} else if !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}

	entries, err := fs.ReadDir(source.FS(), ".")
	if err != nil {
		return nil, err
	}
	packages := make([]Package, 0, len(entries))
	ids := make(map[string]bool, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		dir, err := source.OpenRoot(name)
		if err != nil {
			return nil, err
		}
		_, descriptorErr := dir.Lstat("connector.yaml")
		_, manifestErr := dir.Lstat("manifest.yaml")
		if errors.Is(descriptorErr, fs.ErrNotExist) && errors.Is(manifestErr, fs.ErrNotExist) {
			dir.Close()
			continue
		}
		pkg, err := readPackage(dir)
		dir.Close()
		if err != nil {
			return nil, fmt.Errorf("connector package %q: %w", name, err)
		}
		if ids[pkg.Definition.ID] {
			return nil, fmt.Errorf("duplicate connector %q", pkg.Definition.ID)
		}
		ids[pkg.Definition.ID] = true
		packages = append(packages, pkg)
	}
	slices.SortFunc(packages, func(a, b Package) int {
		return strings.Compare(a.Definition.ID, b.Definition.ID)
	})
	return packages, nil
}

func readPackage(dir *os.Root) (Package, error) {
	var descriptor packageDescriptor
	if err := readYAML(dir, "connector.yaml", &descriptor); err != nil {
		return Package{}, err
	}
	var doc packageManifest
	if _, err := dir.Lstat("manifest.yaml"); err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			return Package{}, err
		}
	} else {
		if err := readYAML(dir, "manifest.yaml", &doc); err != nil {
			return Package{}, err
		}
		if doc.CLI.Install != nil {
			return Package{}, cli.ErrExternalInstall
		}
		return assemblePackage(dir.Name(), descriptor, &doc)
	}
	return assemblePackage(dir.Name(), descriptor, nil)
}

func assemblePackage(directory string, descriptor packageDescriptor, doc *packageManifest) (Package, error) {
	if !manifest.ValidID.MatchString(descriptor.ID) || strings.TrimSpace(descriptor.Title) == "" ||
		strings.TrimSpace(descriptor.Description) == "" {
		return Package{}, errors.New("connector.yaml: id, title and description are required")
	}
	pkg := Package{
		Definition: connectorcontract.Definition{
			ID:             descriptor.ID,
			Name:           descriptor.Title,
			Description:    descriptor.Description,
			ManagementKind: connectorcontract.PolicyOnly,
			Methods:        []connectorcontract.Method{},
		},
		Directory:         directory,
		AuthMode:          "none",
		Authorize:         descriptor.Auth.Authorize,
		VisibleInSettings: true,
		Commands:          make(map[string]string),
		Methods:           make(map[string]ManifestMethod),
		Sync:              descriptor.Sync,
	}
	if pkg.Sync != nil {
		if err := pkg.Sync.validate(); err != nil {
			return Package{}, fmt.Errorf("connector.yaml: %w", err)
		}
	}
	aliases := make(map[string]bool, len(descriptor.Aliases))
	for _, alias := range descriptor.Aliases {
		if alias == "" || strings.TrimSpace(alias) != alias || strings.ContainsFunc(alias, unicode.IsControl) {
			return Package{}, errors.New("connector.yaml: invalid alias")
		}
		key := strings.ToLower(alias)
		if !aliases[key] {
			pkg.Aliases = append(pkg.Aliases, alias)
			aliases[key] = true
		}
	}
	references := make(map[string]bool)
	for _, feature := range descriptor.Features {
		for _, name := range feature.Files {
			if name == "." || !fs.ValidPath(name) || strings.ContainsAny(name, "\\:") ||
				strings.ContainsFunc(name, unicode.IsControl) || !filepath.IsLocal(filepath.FromSlash(name)) {
				return Package{}, errors.New("connector.yaml: feature files must be package-relative paths")
			}
			references[name] = true
		}
	}
	pkg.ReferenceFiles = slices.Sorted(maps.Keys(references))
	pkg.RequiresAuth = descriptor.Auth.Authorize != ""
	if descriptor.RequireAuth != nil {
		pkg.RequiresAuth = *descriptor.RequireAuth
	}

	if doc != nil {
		if err := pkg.addManifest(*doc); err != nil {
			return Package{}, fmt.Errorf("manifest.yaml: %w", err)
		}
	}

	if pkg.RequiresAuth {
		pkg.Definition.ManagementKind = connectorcontract.Auth
		switch pkg.Authorize {
		case "":
			pkg.AuthMode = "registered"
		case "cli":
			pkg.AuthMode = "cli"
		default:
			pkg.AuthMode = "command"
		}
	}
	return pkg, nil
}

func readYAML(dir *os.Root, name string, target any) error {
	const maxSize = 1 << 20
	info, err := dir.Stat(name)
	if err != nil {
		return err
	}
	if !info.Mode().IsRegular() || info.Size() > maxSize {
		return fmt.Errorf("%s: expected a regular YAML file of at most %d bytes", name, maxSize)
	}
	file, err := dir.Open(name)
	if err != nil {
		return err
	}
	defer file.Close()
	reader := &io.LimitedReader{R: file, N: maxSize + 1}
	decoder := yaml.NewDecoder(reader)
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	var trailing yaml.Node
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%s: expected a single YAML document", name)
	}
	if reader.N == 0 {
		return fmt.Errorf("%s: YAML document exceeds %d bytes", name, maxSize)
	}
	return nil
}
