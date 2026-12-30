package speech

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"

	"github.com/dearsprout/sprout/internal/shared/quota"
)

type providerClient struct {
	key  string
	http *http.Client
}

func (c *providerClient) postTo(ctx context.Context, endpoint string, body any, out any) error {
	raw, e := json.Marshal(body)
	if e != nil {
		return e
	}
	req, e := http.NewRequestWithContext(ctx, "POST", endpoint, bytes.NewReader(raw))
	if e != nil {
		return e
	}
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	req.Header.Set("Content-Type", "application/json")
	res, e := c.http.Do(req)
	if e != nil {
		return errors.New("speech provider connection failed")
	}
	defer res.Body.Close()
	if res.StatusCode != 200 {
		raw, _ := io.ReadAll(io.LimitReader(res.Body, 65536))
		if res.StatusCode < 500 && res.StatusCode != 408 && quota.Failure(raw) {
			return quota.ErrExhausted
		}
		if res.StatusCode == http.StatusUnsupportedMediaType || res.StatusCode == http.StatusBadRequest && bytes.Contains(bytes.ToLower(raw), []byte("format")) {
			return errSpeechFormat
		}
		return fmt.Errorf("speech provider HTTP %d", res.StatusCode)
	}
	raw, e = io.ReadAll(io.LimitReader(res.Body, 65537))
	if e != nil || len(raw) > 65536 {
		return errors.New("speech provider response limit")
	}
	if quota.Failure(raw) {
		return quota.ErrExhausted
	}
	return json.Unmarshal(raw, out)
}
