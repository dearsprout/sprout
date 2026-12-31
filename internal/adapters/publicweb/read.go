package publicweb

import (
	networkcontract "github.com/dearsprout/sprout/internal/shared/network"
	publicwebcontract "github.com/dearsprout/sprout/internal/shared/publicweb"
)

import (
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"
)

const ReadTimeout = 15 * time.Second

var readingSlots = make(chan struct{}, 2)

// Read performs an unauthenticated GET only. No cookies, browser profile,
// credentials, environment proxy, script, subresource or follow-up form is used.
func Read(ctx context.Context, rawURL string) (publicwebcontract.Page, error) {
	return read(ctx, rawURL, defaultNetwork())
}

func read(ctx context.Context, rawURL string, network networkState) (page publicwebcontract.Page, err error) {
	page = publicwebcontract.Page{Version: publicwebcontract.Version, URL: rawURL}
	defer func() { page.RetrievedAt = time.Now().UTC(); page.Seal() }()
	fail := func(status, reason string, e error) (publicwebcontract.Page, error) {
		page.Status = status
		page.Reason = reason
		return page, e
	}
	if len(rawURL) > 2048 {
		page.URL = ""
		return fail("blocked", "invalid_url", publicwebcontract.ErrBlocked)
	}
	if !publicwebcontract.AllowedURL(rawURL) {
		return fail("blocked", "invalid_url", publicwebcontract.ErrBlocked)
	}
	ctx, cancel := context.WithTimeout(ctx, ReadTimeout)
	defer cancel()
	select {
	case readingSlots <- struct{}{}:
		defer func() { <-readingSlots }()
	case <-ctx.Done():
		return fail("unavailable", "cancelled", ctx.Err())
	}
	transport := &http.Transport{
		Proxy: nil, DialContext: network.dialContext, DisableKeepAlives: true, DisableCompression: true,
		TLSHandshakeTimeout: 4 * time.Second, ResponseHeaderTimeout: 6 * time.Second,
		MaxResponseHeaderBytes: 32 << 10, MaxConnsPerHost: 2,
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	current := rawURL
	for redirects := 0; ; redirects++ {
		if !publicwebcontract.AllowedURL(current) {
			return fail("blocked", "redirect_destination", publicwebcontract.ErrBlocked)
		}
		parsed, _ := url.Parse(current)
		parsed.Fragment = ""
		current = parsed.String()
		page.FinalURL = current
		request, requestErr := http.NewRequestWithContext(ctx, http.MethodGet, current, nil)
		if requestErr != nil {
			return fail("blocked", "invalid_url", publicwebcontract.ErrBlocked)
		}
		request.Header.Set("User-Agent", "Sprout-PublicReader/1.0")
		request.Header.Set("Accept", "text/html, text/plain;q=0.9")
		request.Header.Set("Accept-Encoding", "gzip")
		if network.screen != nil {
			headers := map[string]string{}
			for key, values := range request.Header {
				headers[key] = strings.Join(values, ", ")
			}
			if screenErr := network.screen(ctx, current, headers); screenErr != nil {
				return fail("blocked", "request_screen", screenErr)
			}
		}
		response, requestErr := client.Do(request)
		if requestErr != nil {
			if errors.Is(requestErr, publicwebcontract.ErrBlocked) {
				return fail("blocked", "destination", publicwebcontract.ErrBlocked)
			}
			if errors.Is(requestErr, publicwebcontract.ErrLimited) {
				return fail("limited", "dns_limit", publicwebcontract.ErrLimited)
			}
			if errors.Is(requestErr, networkcontract.ErrDNS) {
				return fail("unavailable", "dns_unavailable", publicwebcontract.ErrUnavailable)
			}
			if errors.Is(requestErr, networkcontract.ErrProxy) {
				return fail("unavailable", "proxy_unavailable", publicwebcontract.ErrUnavailable)
			}
			if ctx.Err() != nil {
				return fail("unavailable", "cancelled", ctx.Err())
			}
			return fail("unavailable", "network", publicwebcontract.ErrUnavailable)
		}
		page.HTTPStatus = response.StatusCode
		if response.StatusCode >= 300 && response.StatusCode <= 399 && response.StatusCode != 304 {
			_ = response.Body.Close()
			if redirects >= publicwebcontract.MaxRedirects {
				return fail("limited", "redirect_limit", publicwebcontract.ErrLimited)
			}
			location, locationErr := response.Location()
			if locationErr != nil {
				return fail("unavailable", "redirect_location", publicwebcontract.ErrUnavailable)
			}
			// The next hop has a fresh transport connection. DNS is checked again and
			// the exact validated address is dialled, including same-host redirects.
			current = location.String()
			page.Redirects = append(page.Redirects, current)
			page.HTTPStatus = 0
			continue
		}
		if response.StatusCode != http.StatusOK {
			_ = response.Body.Close()
			switch response.StatusCode {
			case 401, 403, 407, 429:
				return fail("blocked", "access_required", publicwebcontract.ErrBlocked)
			}
			return fail("unavailable", "http_status", publicwebcontract.ErrUnavailable)
		}
		if strings.EqualFold(response.Header.Get("cf-mitigated"), "challenge") {
			_ = response.Body.Close()
			return fail("blocked", "access_challenge", publicwebcontract.ErrBlocked)
		}
		media, params, mediaErr := mime.ParseMediaType(response.Header.Get("Content-Type"))
		if mediaErr != nil || media != "text/html" && media != "text/plain" {
			_ = response.Body.Close()
			return fail("unsupported", "content_type", publicwebcontract.ErrUnsupported)
		}
		page.MediaType = media
		charset := strings.ToLower(params["charset"])
		if charset != "" && charset != "utf-8" && charset != "utf8" && charset != "us-ascii" {
			_ = response.Body.Close()
			return fail("unsupported", "charset", publicwebcontract.ErrUnsupported)
		}
		wire, readErr := io.ReadAll(io.LimitReader(response.Body, publicwebcontract.MaxResponseBytes+1))
		_ = response.Body.Close()
		if readErr != nil {
			if ctx.Err() != nil {
				return fail("unavailable", "cancelled", ctx.Err())
			}
			return fail("unavailable", "body_read", publicwebcontract.ErrUnavailable)
		}
		if len(wire) > publicwebcontract.MaxResponseBytes {
			page.Truncated = true
			return fail("limited", "response_bytes", publicwebcontract.ErrLimited)
		}
		entity := wire
		switch strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Encoding"))) {
		case "", "identity":
		case "gzip":
			decoder, e := gzip.NewReader(bytes.NewReader(wire))
			if e != nil {
				return fail("unavailable", "content_encoding", publicwebcontract.ErrUnavailable)
			}
			entity, e = io.ReadAll(io.LimitReader(decoder, publicwebcontract.MaxResponseBytes+1))
			closeErr := decoder.Close()
			if e != nil || closeErr != nil {
				return fail("unavailable", "content_encoding", publicwebcontract.ErrUnavailable)
			}
			if len(entity) > publicwebcontract.MaxResponseBytes {
				page.Truncated = true
				return fail("limited", "decoded_bytes", publicwebcontract.ErrLimited)
			}
		default:
			return fail("unsupported", "content_encoding", publicwebcontract.ErrUnsupported)
		}
		if !utf8.Valid(entity) || bytes.IndexByte(entity, 0) >= 0 {
			return fail("unsupported", "text_encoding", publicwebcontract.ErrUnsupported)
		}
		page.ResponseBytes = len(entity)
		page.ResponseDigest = publicwebcontract.Digest(entity)
		extracted, extractErr := extract(entity, media, current)
		page.PublicationConflict = extracted.publicationConflict
		page.ExtraImages = extracted.extraImages
		page.Title, page.Publication, page.Paragraphs, page.Cover = extracted.title, extracted.publication, extracted.paragraphs, extracted.cover
		page.Links, page.LinksTruncated, page.LinksOmitted = extracted.links, extracted.linksTruncated, extracted.linksOmitted
		if extractErr != nil {
			switch {
			case errors.Is(extractErr, publicwebcontract.ErrBlocked):
				page.Paragraphs = nil
				page.Links = nil
				return fail("blocked", "access_required", publicwebcontract.ErrBlocked)
			case errors.Is(extractErr, publicwebcontract.ErrLimited):
				page.Truncated = true
				return fail("limited", "extracted_text", publicwebcontract.ErrLimited)
			default:
				return fail("unsupported", "document_parse", publicwebcontract.ErrUnsupported)
			}
		}
		page.Truncated = extracted.truncated
		if page.Truncated && !page.HasEvidenceText() {
			return fail("limited", "extracted_text", publicwebcontract.ErrLimited)
		}
		if len(page.Paragraphs) == 0 {
			return fail("empty", "no_readable_text", publicwebcontract.ErrUnavailable)
		}
		page.Status = "success"
		page.Complete = !page.Truncated
		return page, nil
	}
}
