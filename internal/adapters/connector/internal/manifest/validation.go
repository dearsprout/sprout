// Package manifest validates connector declaration fields and assets.
package manifest

import (
	"bytes"
	"image/png"
	"regexp"
	"strings"
)

var (
	ValidID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
)

func ValidPermission(value string) bool {
	return value == "allow" || value == "ask" || value == "deny"
}

// A declared sequence can include fixed flags and Google shortcut verbs.
func ValidCommand(command string) bool {
	for i, word := range strings.Split(command, " ") {
		if i > 0 {
			word = strings.TrimPrefix(word, "--")
		}
		if !ValidID.MatchString(strings.TrimPrefix(word, "+")) {
			return false
		}
	}
	return true
}

func ValidPNG(data []byte) bool {
	cfg, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width != cfg.Height || cfg.Width < 96 || cfg.Width > 1024 {
		return false
	}
	_, err = png.Decode(bytes.NewReader(data))
	return err == nil
}
