package contract

import (
	"crypto/ecdh"
	"encoding/base64"
	webpush "github.com/SherClockHolmes/webpush-go"
	"github.com/dearsprout/sprout/internal/shared/network"
	recorderr "github.com/dearsprout/sprout/internal/shared/record"
	"net/url"
)

type WebSubscription struct {
	webpush.Subscription
	Enabled bool `json:"enabled"`
}

func (s WebSubscription) Validate() error {
	endpoint, err := url.Parse(s.Endpoint)
	if err != nil || len(s.Endpoint) > 4096 || endpoint.Scheme != "https" ||
		endpoint.Hostname() == "" || endpoint.User != nil || endpoint.Fragment != "" ||
		(endpoint.Port() != "" && endpoint.Port() != "443") || endpoint.Path == "" ||
		!network.ValidHost(endpoint.Hostname()) {
		return recorderr.ErrInvalid
	}
	public, err := base64.RawURLEncoding.DecodeString(s.Keys.P256dh)
	if err != nil || len(public) != 65 {
		return recorderr.ErrInvalid
	}
	if _, err := ecdh.P256().NewPublicKey(public); err != nil {
		return recorderr.ErrInvalid
	}
	auth, err := base64.RawURLEncoding.DecodeString(s.Keys.Auth)
	if err != nil || len(auth) != 16 {
		return recorderr.ErrInvalid
	}
	return nil
}
