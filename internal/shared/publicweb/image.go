package publicweb

import (
	"net/url"
)

const MaxImageBytes = 512 << 10

type Image struct {
	MediaType string
	Data      []byte
}

func SafeImageURL(raw string) bool {
	if !AllowedURL(raw) {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}
