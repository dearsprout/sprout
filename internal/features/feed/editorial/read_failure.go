package editorial

import (
	"context"
	"errors"
	"strconv"

	"github.com/dearsprout/sprout/internal/shared/publicweb"
)

// Only host-defined codes can enter the journal and subsequent search briefs.
// Keep the adapter's finer reason (e.g. wire vs decoded size) on the receipt.
func readFailure(page publicweb.Page, err error) string {
	switch page.Reason {
	case "injection_review":
		return "page_injection_review"
	case "request_screen":
		return "page_outbound_review"
	case "destination", "redirect_destination", "invalid_url":
		return "page_ssrf_blocked"
	case "redirect_limit", "redirect_location":
		return "page_redirect"
	case "dns_unavailable", "dns_limit":
		return "page_dns"
	case "proxy_unavailable":
		return "page_proxy"
	case "network", "body_read":
		return "page_network"
	case "response_bytes", "decoded_bytes", "extracted_text":
		return "page_size_limit"
	case "content_type":
		return "page_content_type"
	case "content_encoding", "text_encoding", "charset":
		return "page_encoding"
	case "document_parse":
		return "page_parse"
	case "no_readable_text":
		return "page_empty"
	}
	switch {
	case page.HTTPStatus >= 100 && page.HTTPStatus <= 599 && page.HTTPStatus != 200:
		return "page_http_" + strconv.Itoa(page.HTTPStatus)
	case errors.Is(err, context.DeadlineExceeded):
		return "page_timeout"
	case page.Status == "blocked" || errors.Is(err, publicweb.ErrBlocked):
		return "page_access_blocked"
	case page.Status == "limited" || errors.Is(err, publicweb.ErrLimited):
		return "page_size_limit"
	case page.Status == "empty":
		return "page_empty"
	case page.Status == "unsupported" || errors.Is(err, publicweb.ErrUnsupported):
		return "page_unsupported"
	case err != nil || page.Status == "unavailable":
		return "page_unavailable"
	default:
		return "page_invalid"
	}
}
