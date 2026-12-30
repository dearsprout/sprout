package model

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"net/http"
	"strings"
	"time"

	"github.com/dearsprout/sprout/internal/shared/media"
	"github.com/dearsprout/sprout/internal/shared/publicweb"
	_ "golang.org/x/image/webp"
)

func tokenPlanBody(model string, in media.ImageRequest) []byte {
	content := make([]map[string]string, 0, len(in.References)+1)
	for _, ref := range in.References {
		content = append(content, map[string]string{"image": "data:" + ref.MediaType + ";base64," + base64.StdEncoding.EncodeToString(ref.Data)})
	}
	content = append(content, map[string]string{"text": in.Prompt})
	params := map[string]any{"size": "1024*1024", "n": 1, "watermark": false}
	// Wan 2.7 does not accept prompt_extend, even for image editing.
	if model != "wan2.7-image" && model != "wan2.7-image-pro" {
		params["prompt_extend"] = false
	}
	body, _ := json.Marshal(map[string]any{
		"model":      model,
		"input":      map[string]any{"messages": []any{map[string]any{"role": "user", "content": content}}},
		"parameters": params,
	})
	return body
}

type tokenPlanOutput struct {
	Choices []struct {
		FinishReason string `json:"finish_reason"`
		Message      struct {
			Content []struct {
				Image string `json:"image"`
			} `json:"content"`
		} `json:"message"`
	} `json:"choices"`
}

func (c *ImageClient) tokenPlanResult(ctx context.Context, output tokenPlanOutput, format string) ([]byte, error) {
	if len(output.Choices) == 0 {
		return nil, media.ImageFailed("no_image")
	}
	choice := output.Choices[0]
	if strings.EqualFold(choice.FinishReason, "content_filter") {
		return nil, media.ErrImageRejected
	}
	for _, part := range choice.Message.Content {
		if part.Image == "" {
			continue
		}
		if raw, ok := strings.CutPrefix(part.Image, "data:"); ok {
			header, encoded, ok := strings.Cut(raw, ",")
			typ, base64Encoding := strings.CutSuffix(header, ";base64")
			typ, _, _ = mime.ParseMediaType(typ)
			if !ok || !base64Encoding || !generatedType(typ) {
				return nil, media.ImageFailed("unsupported_format")
			}
			body, err := decodeInlineImage(encoded)
			if err != nil {
				return nil, err
			}
			return convertGenerated(body, typ, format)
		}
		body, typ, err := c.downloadResult(ctx, part.Image)
		if err != nil {
			return nil, err
		}
		return convertGenerated(body, typ, format)
	}
	return nil, media.ImageFailed("no_image")
}

func generatedType(typ string) bool {
	return strings.HasPrefix(typ, "image/") || typ == "application/octet-stream"
}

// Downloads have no credentials, cookies, proxy environment or redirects. The
// public route independently validates DNS answers and pins the dial address.
func (c *ImageClient) downloadResult(ctx context.Context, address string) ([]byte, string, error) {
	return c.config.download(ctx, address, "image/png,image/jpeg,image/webp", "Sprout-Image/1.0", media.MaxGeneratedImageBytes, 30*time.Second, generatedType)
}
func (cfg ImageConfig) download(ctx context.Context, address, accept, agent string, limit int, timeout time.Duration, allowed func(string) bool) ([]byte, string, error) {
	// The provider may sign plain HTTP links; the object store serves both schemes.
	if rest, ok := strings.CutPrefix(address, "http://"); ok {
		address = "https://" + rest
	}
	if cfg.PublicTransport == nil || cfg.ScreenPublic == nil || !strings.HasPrefix(address, "https://") || !publicweb.AllowedURL(address) {
		return nil, "", media.ImageFailed("egress_denied")
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return nil, "", media.ImageFailed("egress_denied")
	}
	headers := map[string]string{"Accept": accept, "User-Agent": agent}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	if err = cfg.ScreenPublic(ctx, address, headers); err != nil {
		return nil, "", &media.ImageFailure{Kind: "egress_denied", Public: imageIOError(err)}
	}
	client := &http.Client{Transport: cfg.PublicTransport, CheckRedirect: noImageRedirect}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", &media.ImageFailure{Kind: "download", Public: imageIOError(err)}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, "", imageHTTPError("download_http", resp.StatusCode, "")
	}
	typ, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	untyped := typ == "application/octet-stream" || resp.Header.Get("Content-Type") == ""
	if !untyped && (err != nil || !allowed(typ)) {
		return nil, "", media.ImageFailed("unsupported_format")
	}
	if resp.ContentLength > int64(limit) {
		return nil, "", media.ImageFailed("size_limit")
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	if err != nil {
		return nil, "", &media.ImageFailure{Kind: "download", Public: imageIOError(err)}
	}
	if len(body) > limit {
		return nil, "", media.ImageFailed("size_limit")
	}
	if untyped {
		typ = http.DetectContentType(body)
	}
	return body, typ, nil
}

func convertGenerated(body []byte, typ, format string) ([]byte, error) {
	// Object stores can report another image subtype. Trust only a decoded,
	// bounded raster and always re-encode in the requested format.
	if !generatedType(typ) {
		return nil, media.ImageFailed("unsupported_format")
	}
	return ConvertGenerated(body, format)
}

// ConvertGenerated bounds and decodes the actual raster before encoding it
// in the requested format. Only the downloaded form has a MIME header.
func ConvertGenerated(body []byte, format string) ([]byte, error) {
	if len(body) > media.MaxGeneratedImageBytes {
		return nil, media.ImageFailed("size_limit")
	}
	cfg, kind, err := image.DecodeConfig(bytes.NewReader(body))
	if err != nil {
		return nil, media.ImageFailed("decode")
	}
	if kind != "png" && kind != "jpeg" && kind != "webp" {
		return nil, media.ImageFailed("unsupported_format")
	}
	if cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 4096 || cfg.Height > 4096 {
		return nil, media.ImageFailed("size_limit")
	}
	decoded, _, err := image.Decode(bytes.NewReader(body))
	if err != nil {
		return nil, media.ImageFailed("decode")
	}
	var out bytes.Buffer
	switch format {
	case "png":
		err = png.Encode(&out, decoded)
	case "jpeg":
		err = jpeg.Encode(&out, decoded, &jpeg.Options{Quality: 95})
	default:
		return nil, media.ImageFailed("unsupported_format")
	}
	if err != nil {
		return nil, media.ImageFailed("encode")
	}
	if out.Len() > media.MaxGeneratedImageBytes {
		return nil, media.ImageFailed("size_limit")
	}
	return out.Bytes(), nil
}
