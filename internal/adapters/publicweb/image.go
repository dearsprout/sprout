package publicweb

import (
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"

	"bytes"
	"context"
	"github.com/dearsprout/sprout/internal/shared/network"
	"image"
	"image/jpeg"
	"image/png"
	"io"
	"mime"
	"net/http"
	"time"
)

const maxImagePixels = 4 << 20

// NewImageReader uses the same validated public DNS dialer as the text
// reader. It only handles already observed image URLs.
func NewImageReader(config network.Route) (func(context.Context, string) (publicwebcontract.Image, error), error) {
	n, err := configuredNetwork(config)
	if err != nil {
		return nil, err
	}
	return func(ctx context.Context, address string) (publicwebcontract.Image, error) {
		return readImage(ctx, address, n)
	}, nil
}

func readImage(ctx context.Context, address string, n networkState) (publicwebcontract.Image, error) {
	if !publicwebcontract.SafeImageURL(address) {
		return publicwebcontract.Image{}, publicwebcontract.ErrBlocked
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	select {
	case readingSlots <- struct{}{}:
		defer func() { <-readingSlots }()
	case <-ctx.Done():
		return publicwebcontract.Image{}, ctx.Err()
	}
	transport := &http.Transport{
		DialContext: n.dialContext, DisableKeepAlives: true, DisableCompression: true,
		TLSHandshakeTimeout: 3 * time.Second, ResponseHeaderTimeout: 3 * time.Second, MaxResponseHeaderBytes: 16 << 10,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, address, nil)
	if err != nil {
		return publicwebcontract.Image{}, publicwebcontract.ErrBlocked
	}
	req.Header.Set("Accept", "image/png,image/jpeg")
	req.Header.Set("User-Agent", "Sprout-PublicReader/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return publicwebcontract.Image{}, publicwebcontract.ErrUnavailable
	}
	defer resp.Body.Close()
	mediaType, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if resp.StatusCode != http.StatusOK || err != nil || mediaType != "image/jpeg" && mediaType != "image/png" {
		return publicwebcontract.Image{}, publicwebcontract.ErrUnsupported
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, publicwebcontract.MaxImageBytes+1))
	if err != nil {
		return publicwebcontract.Image{}, publicwebcontract.ErrUnavailable
	}
	if len(data) > publicwebcontract.MaxImageBytes {
		return publicwebcontract.Image{}, publicwebcontract.ErrLimited
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || mediaType != "image/"+format || config.Width < 1 || config.Height < 1 ||
		config.Width > 4096 || config.Height > 4096 || config.Width*config.Height > maxImagePixels {
		return publicwebcontract.Image{}, publicwebcontract.ErrUnsupported
	}
	decoded, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return publicwebcontract.Image{}, publicwebcontract.ErrUnsupported
	}
	var clean bytes.Buffer
	if format == "jpeg" {
		err = jpeg.Encode(&clean, decoded, &jpeg.Options{Quality: 83})
	} else {
		err = png.Encode(&clean, decoded)
	}
	if err != nil || clean.Len() > publicwebcontract.MaxImageBytes {
		return publicwebcontract.Image{}, publicwebcontract.ErrLimited
	}
	return publicwebcontract.Image{MediaType: mediaType, Data: clean.Bytes()}, nil
}
