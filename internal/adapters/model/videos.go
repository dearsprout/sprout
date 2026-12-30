package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"mime"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

type VideoConfig = ImageConfig

type VideoClient struct {
	config       VideoConfig
	http         *http.Client
	pollInterval time.Duration
}

func NewVideos(config VideoConfig) *VideoClient {
	c := &VideoClient{config: config, pollInterval: 10 * time.Second, http: &http.Client{
		Timeout: media.VideoTimeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}}
	if u, err := url.Parse(config.Endpoint); err == nil && config.EndpointTransport != nil {
		t := config.EndpointTransport(u)
		t.ResponseHeaderTimeout = 0
		t.DisableKeepAlives = true
		c.http.Transport = t
	}
	return c
}

func (c *VideoClient) Available() bool {
	u, err := url.Parse(c.config.Endpoint)
	return err == nil && u.Hostname() != "" && u.User == nil && u.Fragment == "" &&
		(u.Scheme == "https" || u.Scheme == "http" && (strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback())) &&
		strings.TrimSpace(c.config.Model) != "" && (c.config.Protocol != tokenPlanVideo || c.config.APIKey != "")
}

func (c *VideoClient) GenerateVideo(ctx context.Context, in media.VideoRequest) (media.GeneratedVideo, error) {
	var result media.GeneratedVideo
	if !c.Available() {
		return result, media.ErrVideoUnavailable
	}
	if c.config.Protocol == tokenPlanVideo {
		return c.asyncVideo(ctx, in)
	}
	if in.TaskID != "" || len(in.References) > 0 || in.Duration != 0 || in.Ratio != "" {
		return result, media.VideoError("当前视频协议仅支持文字提示词")
	}
	prompt, key := in.Prompt, in.Key
	body, err := json.Marshal(struct {
		Model  string `json:"model"`
		Prompt string `json:"prompt"`
		Format string `json:"format"`
	}{c.config.Model, prompt, "mp4"})
	if err != nil {
		return result, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.config.Endpoint, bytes.NewReader(body))
	if err != nil {
		return result, media.ErrVideoUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "video/mp4, application/json")
	if key != "" {
		req.Header.Set("Idempotency-Key", key)
	}
	if c.config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.config.APIKey)
	}
	response, err := c.http.Do(req)
	if err != nil {
		return result, videoError(imageIOError(err))
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 65536))
		code := ""
		if quota.Failure(raw) {
			code = "insufficient_quota"
		}
		return result, videoError(imageStatus(response.StatusCode, code))
	}
	contentType, _, _ := mime.ParseMediaType(response.Header.Get("Content-Type"))
	switch contentType {
	case "video/mp4":
		result.Content, err = readVideoProviderBody(response.Body, media.MaxVideoBytes)
	case "application/json":
		return decodeVideoProviderJSON(response.Body)
	default:
		err = errors.New("video endpoint did not return MP4 or inline JSON")
	}
	return result, err
}

func readVideoProviderBody(reader io.Reader, limit int) ([]byte, error) {
	data, err := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) > limit {
		return nil, errors.New("video endpoint returned empty or oversized content")
	}
	return data, nil
}

func decodeVideoProviderJSON(reader io.Reader) (media.GeneratedVideo, error) {
	var result media.GeneratedVideo
	limit := base64.StdEncoding.EncodedLen(media.MaxVideoBytes) + base64.StdEncoding.EncodedLen(media.MaxThumbnailBytes) + 64<<10
	body, err := readVideoProviderBody(reader, limit)
	if err != nil {
		return result, err
	}
	var response struct {
		Data []struct {
			Video     string `json:"b64_json"`
			Thumbnail string `json:"thumbnail_b64_json"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &response) != nil || len(response.Data) != 1 {
		return result, errors.New("video endpoint did not return one inline video")
	}
	result.Content, err = base64.StdEncoding.DecodeString(response.Data[0].Video)
	if err != nil || len(result.Content) == 0 || len(result.Content) > media.MaxVideoBytes {
		return media.GeneratedVideo{}, errors.New("video endpoint returned an invalid or oversized MP4")
	}
	result.Thumbnail, err = base64.StdEncoding.DecodeString(response.Data[0].Thumbnail)
	if err != nil || len(result.Thumbnail) > media.MaxThumbnailBytes {
		return media.GeneratedVideo{}, errors.New("video endpoint returned an invalid or oversized thumbnail")
	}
	return result, nil
}
