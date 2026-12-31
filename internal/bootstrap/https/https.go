package https

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	setup "github.com/dearsprout/sprout/internal/features/setup/contract"
	localnet "github.com/dearsprout/sprout/internal/shared/network"
)

// The listener, CA and public endpoints survive assistant resets. Only the
// configuration writer belongs to the replaceable runtime generation.
type Server struct {
	home, address string
	state         atomic.Pointer[httpsState]
	mu            sync.Mutex
	save          func(context.Context, bool, func()) error
}

type httpsState struct {
	public []byte
	info   setup.HTTPSStatus
	config *tls.Config
}

func Open(home, address string, enabled bool) (*Server, error) {
	h := &Server{home: home, address: address}
	state, err := h.prepare(enabled, false)
	if err != nil {
		if enabled {
			return nil, err
		}
		// A damaged or inaccessible CA must not prevent plain HTTP startup.
		state = &httpsState{}
	}
	h.state.Store(state)
	return h, nil
}

func caTargetIPs(address string) []net.IP {
	host, _, err := net.SplitHostPort(address)
	if err != nil {
		return nil
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return nil
	}
	if ip.IsUnspecified() {
		return localnet.LocalInterfaceIPs(ip.To4() != nil)
	}
	return []net.IP{ip}
}

func (h *Server) prepare(enabled, reset bool) (*httpsState, error) {
	previous := h.state.Load()
	create := enabled && (previous == nil || len(previous.public) == 0)
	ca, err := openLocalCA(h.home, create, reset, caTargetIPs(h.address)...)
	if err != nil {
		return nil, fmt.Errorf("%w。请检查文件或用 sprout https reset 重建并重新信任", err)
	}
	if ca == nil {
		if enabled {
			return nil, errors.New("本机 CA 已丢失，请用 sprout https reset 重建并重新信任")
		}
		return &httpsState{}, nil
	}
	if !reset && previous != nil && len(previous.public) > 0 && previous.info.Fingerprint != Fingerprint(ca.cert.Raw) {
		return nil, errors.New("本机 CA 已被替换，请检查文件或用 sprout https reset 重建并重新信任")
	}
	s := &httpsState{public: ca.cert.Raw, info: caInfo(ca, h.address, enabled)}
	if enabled && !reset && previous != nil && previous.config != nil {
		// Repeated enable still checks the on-disk CA, but retains the same
		// server certificate and session tickets.
		return previous, nil
	}
	if enabled {
		host, _, _ := net.SplitHostPort(h.address)
		ip := net.ParseIP(host)
		issuer := &leafIssuer{ca: ca}
		get := func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			if ip != nil && ip.IsUnspecified() {
				var permitted []net.IP
				for _, candidate := range localnet.LocalInterfaceIPs(ip.To4() != nil) {
					for _, r := range ca.cert.PermittedIPRanges {
						if r.Contains(candidate) {
							permitted = append(permitted, candidate)
							break
						}
					}
				}
				return issuer.certificateFor(permitted, time.Now())
			}
			return issuer.certificate(ip, time.Now())
		}
		if _, err := get(nil); err != nil {
			return nil, err
		}
		s.config = &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"}, GetCertificate: get}
	}
	return s, nil
}

func Fingerprint(der []byte) string {
	digest := sha256.Sum256(der)
	return strings.ReplaceAll(fmt.Sprintf("% X", digest), " ", ":")
}

func caInfo(ca *localCA, address string, enabled bool) setup.HTTPSStatus {
	info := setup.HTTPSStatus{Enabled: enabled}
	if enabled {
		info.URL = "https://" + localnet.AdvertiseAddress(address)
	}
	if ca != nil {
		info.CertificateURL = setup.CertificatePath
		info.Fingerprint = Fingerprint(ca.cert.Raw)
		info.ExpiresAt = ca.cert.NotAfter.UTC().Format(time.RFC3339)
	}
	return info
}

func (h *Server) HTTPSStatus() setup.HTTPSStatus {
	info := h.state.Load().info
	if !info.Enabled {
		return setup.HTTPSStatus{}
	}
	return info
}

func (h *Server) CertificateDER() []byte { return h.state.Load().public }
func (h *Server) TLSConfig() *tls.Config { return h.state.Load().config }

func (h *Server) Attach(save func(context.Context, bool, func()) error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.save = save
}

func (h *Server) SetHTTPS(ctx context.Context, enabled bool) (setup.HTTPSStatus, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.save == nil {
		return setup.HTTPSStatus{}, errors.New("助理正在重置，请稍后重试")
	}
	previous := h.state.Load()
	next := &httpsState{public: previous.public, info: previous.info}
	next.info.Enabled, next.info.URL = false, ""
	if enabled {
		var err error
		next, err = h.prepare(true, false)
		if err != nil {
			return setup.HTTPSStatus{}, err
		}
	}
	err := h.save(ctx, enabled, func() { h.state.Store(next) })
	if err != nil {
		return setup.HTTPSStatus{}, errors.New("无法保存 settings.https，请检查配置文件、版本和权限")
	}
	return next.info.Absolute(localnet.AdvertiseAddress(h.address)), nil
}

func (h *Server) resetCA() (setup.HTTPSStatus, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	next, err := h.prepare(h.state.Load().info.Enabled, true)
	if err != nil {
		return setup.HTTPSStatus{}, err
	}
	h.state.Store(next)
	return next.info.Absolute(localnet.AdvertiseAddress(h.address)), nil
}
