package contract

import (
	"errors"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	LocalProvider = "local_qwen_asr"
	LocalModel    = "Qwen3-ASR-0.6B"
	NotDownloaded = "not_downloaded"
	Downloading   = "downloading"
	Verifying     = "verifying"
	Preparing     = "preparing"
	Ready         = "ready"
	Failed        = "failed"
	Unsupported   = "unsupported"
)

var (
	ErrLocalInUse       = errors.New("本机听写模型正在使用")
	ErrLocalUnsupported = errors.New("本机听写仅支持 Apple 芯片的 Mac")
)

type LocalChange struct {
	Retry      bool
	Remove     bool
	Vocabulary []string
}

type LocalSpeech struct {
	Revision        int64    `json:"revision"`
	Supported       bool     `json:"supported"`
	Selected        bool     `json:"selected"`
	State           string   `json:"state"`
	DownloadedBytes int64    `json:"downloadedBytes"`
	TotalBytes      int64    `json:"totalBytes"`
	DiskBytes       int64    `json:"diskBytes"`
	Reason          string   `json:"reason,omitempty"`
	Vocabulary      []string `json:"vocabulary"`
}

// Keep the prompt small relative to the audio context. Two entries are
// reserved for the product and current assistant, independently of user edits.
func Vocabulary(words []string, limit int) []string {
	out := []string{}
	seen := map[string]bool{}
	remaining := 512
	for _, word := range words {
		word = strings.Map(func(r rune) rune {
			if unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == '<' || r == '>' {
				return -1
			}
			return r
		}, word)
		word = strings.Join(strings.Fields(word), " ")
		if word == "" {
			continue
		}
		if utf8.RuneCountInString(word) > 32 {
			word = string([]rune(word)[:32])
		}
		key := strings.ToLower(word)
		if seen[key] {
			continue
		}
		if len(out) >= limit || utf8.RuneCountInString(word) > remaining {
			break
		}
		remaining -= utf8.RuneCountInString(word)
		out = append(out, word)
		seen[key] = true
	}
	return out
}
