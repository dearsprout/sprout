package contract

const CertificatePath = "/certificate/sprout-ca.cer"

// HTTPSStatus contains only public information. The web API uses a relative
// certificate path so downloads stay on the request's authenticated origin.
type HTTPSStatus struct {
	Enabled        bool   `json:"enabled"`
	URL            string `json:"url,omitempty"`
	CertificateURL string `json:"certificateUrl,omitempty"`
	Fingerprint    string `json:"fingerprint,omitempty"`
	ExpiresAt      string `json:"expiresAt,omitempty"`
}

// Absolute uses HTTP for bootstrapping trust on a new device.
func (s HTTPSStatus) Absolute(address string) HTTPSStatus {
	if s.CertificateURL == CertificatePath {
		s.CertificateURL = "http://" + address + CertificatePath
	}
	return s
}
