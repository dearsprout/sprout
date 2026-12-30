package release

import (
	"net"
	"net/url"

	updates "github.com/dearsprout/sprout/internal/features/updates/contract"
)

func Problem(code, message string) *updates.UpdateProblem {
	return &updates.UpdateProblem{Code: code, Message: message}
}
func Loopback(u *url.URL) bool {
	return u.Hostname() == "localhost" || net.ParseIP(u.Hostname()).IsLoopback()
}
func Address(raw string) (*url.URL, error) {
	if raw == "" {
		return nil, Problem("release_url_missing", "未设置发布地址")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery || u.Scheme != "https" && !(u.Scheme == "http" && Loopback(u)) {
		return nil, Problem("release_url_invalid", "发布地址须使用 HTTPS 或本机回环地址。")
	}
	return u, nil
}
