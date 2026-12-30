package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/quota"
)

const tokenPlanImage = "bailian-token-plan-image"

type ImageConfig struct {
	Protocol, Endpoint, Model, APIKey string
	EndpointTransport                 func(*url.URL) *http.Transport
	PublicTransport                   http.RoundTripper
	ScreenPublic                      func(context.Context, string, map[string]string) error
}

type ImageClient struct {
	config ImageConfig
}

func NewImages(config ImageConfig) *ImageClient { return &ImageClient{config: config} }

func (c *ImageClient) Available() bool {
	u, err := url.Parse(c.config.Endpoint)
	return err == nil && u.Hostname() != "" && u.User == nil && u.Fragment == "" &&
		(u.Scheme == "https" || (u.Scheme == "http" && (strings.EqualFold(u.Hostname(), "localhost") || net.ParseIP(u.Hostname()).IsLoopback()))) &&
		(c.config.Protocol == "image_generation" || c.config.Protocol == tokenPlanImage && strings.TrimSpace(c.config.APIKey) != "") &&
		strings.TrimSpace(c.config.Model) != ""
}

func (c *ImageClient) ImageProtocol(context.Context) string {
	if !c.Available() {
		return ""
	}
	return c.config.Protocol
}

func noImageRedirect(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }

func (c *ImageClient) GenerateImage(ctx context.Context, in media.ImageRequest) ([]byte, error) {
	if !c.Available() {
		return nil, media.ErrImageUnavailable
	}
	var body []byte
	if c.config.Protocol == tokenPlanImage {
		if len(in.References) > 3 {
			return nil, media.ImageFailed("reference_limit")
		}
		body = tokenPlanBody(c.config.Model, in)
	} else {
		if len(in.References) > 0 {
			return nil, media.ErrImageReferences
		}
		body, _ = json.Marshal(map[string]any{"model": c.config.Model, "prompt": in.Prompt, "output_format": in.Format, "n": 1})
	}
	ctx, cancel := context.WithTimeout(ctx, 170*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.config.Endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, media.ErrImageUnavailable
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if in.Key != "" {
		req.Header.Set("Idempotency-Key", in.Key)
	}
	if c.config.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.config.APIKey)
	}
	client := &http.Client{CheckRedirect: noImageRedirect}
	if c.config.EndpointTransport != nil {
		transport := c.config.EndpointTransport(req.URL)
		transport.ResponseHeaderTimeout = 0 // The request context covers synchronous generation.
		transport.DisableKeepAlives = true
		client.Transport = transport
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, &media.ImageFailure{Kind: "submit", Public: imageIOError(err)}
	}
	defer resp.Body.Close()
	limit := base64.StdEncoding.EncodedLen(media.MaxGeneratedImageBytes) + (64 << 10)
	if resp.StatusCode != http.StatusOK {
		limit = 64 << 10
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit+1)))
	if err != nil && resp.StatusCode != http.StatusOK {
		return nil, imageHTTPError("submit_http", resp.StatusCode, "")
	}
	if err != nil {
		return nil, &media.ImageFailure{Kind: "submit", Public: imageIOError(err)}
	}
	var response struct {
		Code  string `json:"code"`
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Images []struct {
			Base64 string `json:"b64_json"`
		} `json:"data"`
		Output tokenPlanOutput `json:"output"`
	}
	if len(data) > limit || json.Unmarshal(data, &response) != nil {
		if resp.StatusCode != http.StatusOK {
			return nil, imageHTTPError("submit_http", resp.StatusCode, "")
		}
		if len(data) > limit {
			return nil, media.ImageFailed("size_limit")
		}
		return nil, media.ImageFailed("decode")
	}
	code := response.Code
	if quota.Failure(data) {
		code = "insufficient_quota"
	}
	if code == "" {
		code = response.Error.Code
	}
	if resp.StatusCode != http.StatusOK || code != "" {
		return nil, imageHTTPError("submit_http", resp.StatusCode, code)
	}
	if c.config.Protocol == tokenPlanImage {
		return c.tokenPlanResult(ctx, response.Output, in.Format)
	}
	if len(response.Images) != 1 || response.Images[0].Base64 == "" {
		return nil, media.ImageFailed("no_image")
	}
	return decodeInlineImage(response.Images[0].Base64)
}

func decodeInlineImage(raw string) ([]byte, error) {
	if len(raw) > base64.StdEncoding.EncodedLen(media.MaxGeneratedImageBytes) {
		return nil, media.ImageFailed("size_limit")
	}
	body, err := base64.StdEncoding.DecodeString(raw)
	if len(body) > media.MaxGeneratedImageBytes {
		return nil, media.ImageFailed("size_limit")
	}
	if err != nil || len(body) == 0 {
		return nil, media.ImageFailed("decode")
	}
	return body, nil
}

// Never forward upstream errors, signed URLs, request IDs or response messages.
func imageIOError(err error) error {
	var n net.Error
	if errors.Is(err, context.DeadlineExceeded) || errors.As(err, &n) && n.Timeout() {
		return media.ErrImageTimeout
	}
	return media.ErrImageFailed
}

func imageHTTPError(kind string, status int, code string) error {
	public := imageStatus(status, code)
	if kind == "download_http" && (status == 401 || status == 403) {
		// Expired download signatures say nothing about the model credential.
		public = media.ErrImageFailed
	}
	return &media.ImageFailure{Kind: kind, Status: status, Public: public}
}

func imageStatus(status int, code string) error {
	code = strings.ToLower(code)
	switch {
	case strings.Contains(code, "sensitivecontent"), strings.Contains(code, "inappropriate"), strings.Contains(code, "contentsafety"), strings.Contains(code, "content_filter"), strings.Contains(code, "datainspectionfailed"), strings.Contains(code, "content_policy"):
		return media.ErrImageRejected
	case status < 500 && status != 408 && quota.Exhausted(code):
		return media.ErrImageQuota
	case status == 429, strings.Contains(code, "limit"), strings.Contains(code, "throttl"):
		return media.ErrImageLimited
	case status == 408, status == 504, strings.Contains(code, "timeout"):
		return media.ErrImageTimeout
	case status == 401, status == 403, strings.Contains(code, "invalidapikey"), strings.Contains(code, "modelnotfound"):
		return media.ErrImageUnavailable
	}
	return media.ErrImageFailed
}
