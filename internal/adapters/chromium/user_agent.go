package chromium

import (
	"context"
	"errors"
	"fmt"
	"runtime"
	"strings"
)

// ValidateUserAgent accepts an empty value for the installed browser's default.
// Reject controls before trimming so configuration cannot hide header injection.
func ValidateUserAgent(value string) error {
	if len(value) > 2048 {
		return errors.New("browser user agent exceeds 2048 bytes")
	}
	for i := range len(value) {
		if value[i] < 0x20 || value[i] > 0x7e {
			return errors.New("browser user agent must contain only printable ASCII")
		}
	}
	if value != "" && strings.TrimSpace(value) == "" {
		return errors.New("browser user agent must not be blank")
	}
	return nil
}

type browserVersion struct {
	Product   string `json:"product"`
	UserAgent string `json:"userAgent"`
}

func (e *engine) configureUserAgent(ctx context.Context, session string) error {
	if err := ValidateUserAgent(e.userAgent); err != nil {
		return err
	}
	var version browserVersion
	if err := e.pipe.call(ctx, "Browser.getVersion", "", nil, &version); err != nil {
		return err
	}
	params, err := userAgentOverride(e.userAgent, version, runtime.GOOS, runtime.GOARCH)
	if err != nil {
		return err
	}
	if err := e.pipe.call(ctx, "Emulation.setUserAgentOverride", session, params, nil); err != nil {
		return err
	}
	// Publish only an acknowledged configuration. Child targets reuse this
	// immutable map before their debugger pause is released.
	e.documents.mu.Lock()
	e.documents.userAgent = params
	e.documents.mu.Unlock()
	return nil
}

func userAgentOverride(configured string, version browserVersion, goos, goarch string) (map[string]any, error) {
	if err := ValidateUserAgent(configured); err != nil {
		return nil, err
	}
	if configured != "" {
		// Arbitrary custom strings need not describe Chromium or this host.
		// Omitting metadata suppresses UA Client Hints in CDP; retaining the
		// browser's default hints would contradict such an override.
		return map[string]any{"userAgent": configured}, nil
	}
	if version.UserAgent == "" || ValidateUserAgent(version.UserAgent) != nil {
		return nil, errors.New("Chromium returned an invalid user agent")
	}
	_, fullVersion, ok := strings.Cut(version.Product, "/")
	if !ok || fullVersion == "" {
		return nil, errors.New("Chromium returned an invalid browser version")
	}
	for _, part := range strings.Split(fullVersion, ".") {
		if part == "" || strings.Trim(part, "0123456789") != "" {
			return nil, errors.New("Chromium returned an invalid browser version")
		}
	}
	major, _, _ := strings.Cut(fullVersion, ".")
	platform := map[string]string{"darwin": "macOS", "linux": "Linux", "windows": "Windows"}[goos]
	if platform == "" {
		return nil, fmt.Errorf("unsupported browser platform %q", goos)
	}
	architecture, bitness := goarch, ""
	switch goarch {
	case "amd64":
		architecture, bitness = "x86", "64"
	case "386":
		architecture, bitness = "x86", "32"
	case "arm64":
		architecture, bitness = "arm", "64"
	case "arm":
		architecture, bitness = "arm", "32"
	}
	return map[string]any{
		"userAgent": strings.ReplaceAll(version.UserAgent, "HeadlessChrome/", "Chrome/"),
		"userAgentMetadata": map[string]any{
			"brands":          []map[string]string{{"brand": "Chromium", "version": major}},
			"fullVersionList": []map[string]string{{"brand": "Chromium", "version": fullVersion}},
			"fullVersion":     fullVersion,
			"platform":        platform,
			// Runtime exposes the host OS and architecture, not its release.
			// Leave an unknown release empty rather than infer it from reduced UA.
			"platformVersion": "",
			"architecture":    architecture,
			"bitness":         bitness,
			"model":           "",
			"mobile":          false,
			"wow64":           false,
		},
	}, nil
}
