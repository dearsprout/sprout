package https

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"net"
	"slices"
	"strings"
	"sync"
	"time"
)

type localCA struct {
	cert *x509.Certificate
	key  *ecdsa.PrivateKey
}

func localNetworks() []*net.IPNet {
	var ranges []*net.IPNet
	for _, cidr := range []string{"10.0.0.0/8", "172.16.0.0/12", "192.168.0.0/16", "100.64.0.0/10", "127.0.0.0/8", "fd00::/8", "fe80::/10", "::1/128"} {
		_, network, _ := net.ParseCIDR(cidr)
		ranges = append(ranges, network)
	}
	return ranges
}

func caNetworks(extraIPs ...net.IP) []*net.IPNet {
	ranges := localNetworks()
	for _, raw := range extraIPs {
		if raw == nil || raw.IsUnspecified() || raw.IsMulticast() || raw.IsLinkLocalUnicast() {
			continue
		}
		ip := raw
		bits := 128
		if ip4 := raw.To4(); ip4 != nil {
			ip = ip4
			bits = 32
		}
		if slices.ContainsFunc(ranges, func(r *net.IPNet) bool { return r.Contains(ip) }) {
			continue
		}
		ranges = append(ranges, &net.IPNet{IP: ip, Mask: net.CIDRMask(bits, bits)})
	}
	return ranges
}

func validPermittedIPRanges(got []*net.IPNet) bool {
	base := localNetworks()
	if len(got) < len(base) {
		return false
	}
	if !slices.EqualFunc(got[:len(base)], base, func(a, b *net.IPNet) bool { return a.String() == b.String() }) {
		return false
	}
	for _, extra := range got[len(base):] {
		ones, bits := extra.Mask.Size()
		if ones != bits || (bits != 32 && bits != 128) {
			return false
		}
		if extra.IP == nil || extra.IP.IsUnspecified() || extra.IP.IsMulticast() || extra.IP.IsLinkLocalUnicast() {
			return false
		}
	}
	return true
}

func newLocalCA(id string, now time.Time, extraIPs ...net.IP) (*localCA, error) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}

	template := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "Sprout 本机证书 " + strings.ToUpper(id[:min(8, len(id))])},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(10, 0, 0),
		BasicConstraintsValid: true, IsCA: true, MaxPathLenZero: true,
		KeyUsage:                    x509.KeyUsageCertSign,
		PermittedDNSDomainsCritical: true,
		PermittedDNSDomains:         []string{"localhost", "local"},
		PermittedIPRanges:           caNetworks(extraIPs...),
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return nil, err
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	return &localCA{cert, key}, nil
}

// One atomic file prevents a crash from publishing a mismatched key pair.
func (ca *localCA) encode() ([]byte, error) {
	key, err := x509.MarshalECPrivateKey(ca.key)
	if err != nil {
		return nil, err
	}
	cert := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.cert.Raw})
	return append(cert, pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: key})...), nil
}

func parseLocalCA(raw []byte, now time.Time) (*localCA, error) {
	invalid := errors.New("本机 CA 文件损坏、不完整或证书与密钥不匹配")
	public, rest := pem.Decode(raw)
	secret, rest := pem.Decode(rest)
	if public == nil || public.Type != "CERTIFICATE" || secret == nil || secret.Type != "EC PRIVATE KEY" || len(rest) != 0 {
		return nil, invalid
	}
	cert, err := x509.ParseCertificate(public.Bytes)
	if err != nil {
		return nil, invalid
	}
	key, err := x509.ParseECPrivateKey(secret.Bytes)
	if err != nil || key.Curve != elliptic.P256() || !key.PublicKey.Equal(cert.PublicKey) || cert.CheckSignatureFrom(cert) != nil {
		return nil, invalid
	}
	ca := &localCA{cert, key}
	if canonical, err := ca.encode(); err != nil || !bytes.Equal(raw, canonical) {
		return nil, invalid
	}
	if !cert.IsCA || !cert.MaxPathLenZero || cert.KeyUsage != x509.KeyUsageCertSign || !cert.PermittedDNSDomainsCritical ||
		!slices.Equal(cert.PermittedDNSDomains, []string{"localhost", "local"}) ||
		!validPermittedIPRanges(cert.PermittedIPRanges) {
		return nil, errors.New("本机 CA 用途或名称限制不符合要求")
	}
	if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
		return nil, errors.New("本机 CA 不在有效期内")
	}
	return ca, nil
}

type leafIssuer struct {
	mu   sync.Mutex
	ca   *localCA
	leaf *tls.Certificate
}

func (s *leafIssuer) certificate(ip net.IP, now time.Time) (*tls.Certificate, error) {
	return s.certificateFor([]net.IP{ip}, now)
}

func (s *leafIssuer) certificateFor(ips []net.IP, now time.Time) (*tls.Certificate, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	ca := s.ca
	var target []net.IP
	for _, raw := range ips {
		if raw == nil || raw.IsUnspecified() {
			continue
		}
		if !slices.ContainsFunc(ca.cert.PermittedIPRanges, func(r *net.IPNet) bool { return r.Contains(raw) }) {
			return nil, errors.New("监听 IP 超出本机 CA 的允许范围，请运行 sprout https reset 重建证书")
		}
		if !slices.ContainsFunc(target, func(existing net.IP) bool { return existing.Equal(raw) }) {
			target = append(target, raw)
		}
	}
	if loopback := net.IPv4(127, 0, 0, 1); !slices.ContainsFunc(target, func(existing net.IP) bool { return existing.Equal(loopback) }) {
		target = append(target, loopback)
	}
	if !now.Before(ca.cert.NotAfter) || now.Before(ca.cert.NotBefore) {
		return nil, errors.New("本机 CA 不在有效期内")
	}
	if s.leaf != nil && slices.EqualFunc(s.leaf.Leaf.IPAddresses, target, func(a, b net.IP) bool { return a.Equal(b) }) &&
		!now.Before(s.leaf.Leaf.NotBefore) &&
		(s.leaf.Leaf.NotAfter.Sub(now) >= 30*24*time.Hour || s.leaf.Leaf.NotAfter.Equal(ca.cert.NotAfter)) {
		return s.leaf, nil
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, err
	}
	template := &x509.Certificate{
		Subject:   pkix.Name{CommonName: "Sprout"},
		NotBefore: now.Add(-5 * time.Minute), NotAfter: now.Add(365 * 24 * time.Hour),
		KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true, DNSNames: []string{"localhost"}, IPAddresses: target,
	}
	if template.NotAfter.After(ca.cert.NotAfter) {
		template.NotAfter = ca.cert.NotAfter
	}
	der, err := x509.CreateCertificate(rand.Reader, template, ca.cert, &key.PublicKey, ca.key)
	if err != nil {
		return nil, err
	}
	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		return nil, err
	}
	s.leaf = &tls.Certificate{Certificate: [][]byte{der}, Leaf: leaf, PrivateKey: key}
	return s.leaf, nil
}
