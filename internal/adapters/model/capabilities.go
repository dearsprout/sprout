package model

import (
	"bytes"
	"compress/gzip"
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"

	"github.com/dearsprout/sprout/internal/runtime/llm"
)

// Public metadata only. Never use directory entries as endpoints or account entitlements.
//
//go:embed models.dev.json.gz
var bundled []byte

const maxCatalog = 24 << 20
const catalogURL = "https://models.dev/api.json"

type Capabilities struct {
	entries map[string]map[string]llm.ModelSpec
	tag     string
}

var builtinCapabilities = sync.OnceValue(func() *Capabilities {
	c, err := decodeCatalog(bytes.NewReader(bundled))
	if err != nil {
		panic(err)
	}
	return c
})

func (c *Capabilities) Lookup(provider, name string) (llm.ModelSpec, bool) {
	if c == nil {
		c = builtinCapabilities()
	}
	spec, ok := c.entries[provider][name]
	if !ok && c != builtinCapabilities() {
		return builtinCapabilities().Lookup(provider, name)
	}
	spec.Inputs = slices.Clone(spec.Inputs)
	spec.Thinking = slices.Clone(spec.Thinking)
	return spec, ok
}

func decodeCatalog(r io.Reader) (*Capabilities, error) {
	z, err := gzip.NewReader(r)
	if err != nil {
		return nil, err
	}
	defer z.Close()
	raw, err := io.ReadAll(io.LimitReader(z, maxCatalog+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > maxCatalog {
		return nil, errors.New("oversized capability catalog")
	}
	return parseCatalog(raw, z.Comment)
}

func parseCatalog(raw []byte, tag string) (*Capabilities, error) {
	var all map[string]json.RawMessage
	if err := json.Unmarshal(raw, &all); err != nil {
		return nil, err
	}
	c := &Capabilities{tag: tag, entries: map[string]map[string]llm.ModelSpec{}}
	for _, p := range []string{"alibaba-cn", "alibaba-token-plan-cn", "openai", "minimax-cn"} {
		var vendor struct {
			Models map[string]struct {
				ID         string
				Limit      struct{ Context, Output int }
				Modalities struct{ Input, Output []string }
				Options    []struct {
					Type   string
					Values []string
				} `json:"reasoning_options"`
			}
		}
		if json.Unmarshal(all[p], &vendor) != nil || len(vendor.Models) == 0 {
			return nil, errors.New("incomplete capability catalog")
		}
		entries := map[string]llm.ModelSpec{}
		for name, m := range vendor.Models {
			if !slices.Contains(m.Modalities.Input, "text") || !slices.Contains(m.Modalities.Output, "text") {
				continue
			}
			if m.ID != name || name == "" || m.Limit.Context <= 0 || m.Limit.Context > 100000000 || m.Limit.Output < 0 || m.Limit.Output > 10000000 {
				return nil, errors.New("invalid model limits")
			}
			spec := llm.ModelSpec{Name: name, ContextWindow: m.Limit.Context, MaxOutputTokens: m.Limit.Output, Inputs: []llm.Modality{"text"}, Thinking: []llm.ThinkingMode{llm.ThinkingDefault}}
			if slices.Contains(m.Modalities.Input, "image") {
				spec.Inputs = append(spec.Inputs, "image")
			}
			// Only the Bailian chat adapter supports this combination of wire parameters.
			if p == "alibaba-cn" || p == "alibaba-token-plan-cn" {
				for _, o := range m.Options {
					if o.Type == "toggle" {
						spec.Thinking = append(spec.Thinking, llm.ThinkingEnabled, llm.ThinkingDisabled)
					}
					if o.Type == "effort" && slices.Contains(o.Values, "low") {
						spec.Thinking = append(spec.Thinking, llm.ThinkingLow)
					}
				}
			}
			entries[name] = spec
		}
		if len(entries) == 0 {
			return nil, errors.New("empty capability catalog")
		}
		c.entries[p] = entries
	}
	return c, nil
}

func LoadCapabilities(home string) *Capabilities {
	if home != "" {
		f, err := os.Open(filepath.Join(home, "models.dev.json.gz"))
		if err == nil {
			defer f.Close()
			if c, err := decodeCatalog(f); err == nil {
				return c
			}
		}
	}
	return builtinCapabilities()
}

func (c *Capabilities) Refresh(ctx context.Context, transport func(*url.URL) *http.Transport) (*Capabilities, []byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, catalogURL, nil)
	if err != nil {
		return nil, nil, err
	}
	if c != nil && c.tag != "" {
		req.Header.Set("If-None-Match", c.tag)
	}
	client := http.Client{Timeout: 5 * time.Second, Transport: transport(req.URL), CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	defer client.CloseIdleConnections()
	return fetchCatalog(&client, req)
}

func fetchCatalog(client *http.Client, req *http.Request) (*Capabilities, []byte, error) {
	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == 304 {
		return nil, nil, nil
	}
	if resp.StatusCode != 200 {
		return nil, nil, errors.New("capability catalog unavailable")
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxCatalog+1))
	if err != nil || len(raw) > maxCatalog {
		return nil, nil, errors.New("invalid capability response")
	}
	next, err := parseCatalog(raw, resp.Header.Get("ETag"))
	if err != nil {
		return nil, nil, err
	}
	var buf bytes.Buffer
	z := gzip.NewWriter(&buf)
	z.Comment = next.tag
	if _, err = z.Write(raw); err != nil {
		return nil, nil, err
	}
	if err = z.Close(); err != nil {
		return nil, nil, err
	}
	return next, buf.Bytes(), nil
}

func StoreCapabilities(home string, raw []byte) error {
	f, err := os.CreateTemp(home, ".models-dev-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(raw)
	if e := f.Close(); err == nil {
		err = e
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), filepath.Join(home, "models.dev.json.gz"))
}
