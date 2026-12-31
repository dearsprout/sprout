package https

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestHTTPSNameConstraintsAndRenewal(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	ca, err := newLocalCA(t.TempDir(), now)
	if err != nil {
		t.Fatal(err)
	}
	root := ca.cert
	if !root.IsCA || !root.MaxPathLenZero || root.MaxPathLen != 0 || root.KeyUsage != x509.KeyUsageCertSign || !root.PermittedDNSDomainsCritical || !strings.Contains(root.Subject.CommonName, "Sprout 本机证书 ") || root.NotAfter.Before(now.AddDate(9, 0, 0)) {
		t.Fatal("incorrect CA profile")
	}
	roots := x509.NewCertPool()
	roots.AddCert(root)
	// Issue actual certificates outside the production issuer too: verify
	// that the relying party enforces the critical CA extension itself.
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		allow bool
	}{
		{"localhost", true}, {"sprout.local", true}, {"10.1.2.3", true}, {"172.31.8.1", true}, {"192.168.1.6", true}, {"100.127.255.254", true}, {"127.0.0.1", true}, {"fdab::1", true}, {"fe80::2", true}, {"::1", true},
		{"example.org", false}, {"local.example.org", false}, {"8.8.8.8", false}, {"100.128.0.1", false}, {"fc00::1", false}, {"2606:4700:4700::1111", false},
	} {
		template := &x509.Certificate{NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour), ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
		if ip := net.ParseIP(tc.name); ip != nil {
			template.IPAddresses = []net.IP{ip}
		} else {
			template.DNSNames = []string{tc.name}
		}
		der, err := x509.CreateCertificate(rand.Reader, template, root, &key.PublicKey, ca.key)
		if err != nil {
			t.Fatal(err)
		}
		leaf, err := x509.ParseCertificate(der)
		if err != nil {
			t.Fatal(err)
		}
		_, err = leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: tc.name, CurrentTime: now})
		var invalid x509.CertificateInvalidError
		if tc.allow && err != nil || !tc.allow && (!errors.As(err, &invalid) || invalid.Reason != x509.CANotAuthorizedForThisName) {
			t.Errorf("%s: %v", tc.name, err)
		}
	}
	s := leafIssuer{ca: ca}
	ip := net.ParseIP("192.168.1.6")
	first, err := s.certificate(ip, now)
	if err != nil {
		t.Fatal(err)
	}
	for _, host := range []string{ip.String(), "localhost", "127.0.0.1"} {
		if _, err := first.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: host, CurrentTime: now}); err != nil {
			t.Fatal(err)
		}
	}
	if first.Leaf.NotAfter.Sub(first.Leaf.NotBefore) > 397*24*time.Hour {
		t.Fatal("leaf validity")
	}
	if again, err := s.certificate(ip, now.Add(time.Hour)); err != nil || again != first {
		t.Fatal("leaf not cached", err)
	}
	renewed, err := s.certificate(ip, first.Leaf.NotAfter.Add(-29*24*time.Hour))
	if err != nil || renewed == first || !renewed.Leaf.NotAfter.After(first.Leaf.NotAfter) {
		t.Fatal("renewal failed", err)
	}
	moved, err := s.certificate(net.ParseIP("10.0.0.2"), renewed.Leaf.NotBefore.Add(time.Hour))
	if err != nil || renewed == moved || moved.Leaf.VerifyHostname(ip.String()) == nil || moved.Leaf.VerifyHostname("10.0.0.2") != nil {
		t.Fatal("IP change failed", err)
	}
	if _, err := s.certificate(net.ParseIP("8.8.8.8"), now); err == nil {
		t.Fatal("public IP accepted")
	}
}

func TestHTTPSPrivateCA(t *testing.T) {
	const address = "127.0.0.1:1234"
	for _, mode := range []string{"damaged", "missing", "public", "readonly", "directory", "file symlink", "directory symlink", "mismatch"} {
		t.Run(mode, func(t *testing.T) {
			home := t.TempDir()
			first, err := Open(home, address, true)
			if err != nil {
				t.Fatal(err)
			}
			dir := filepath.Join(home, "tls")
			path := filepath.Join(dir, caFile)
			for p, want := range map[string]os.FileMode{dir: 0700, path: 0600} {
				st, err := os.Lstat(p)
				if err != nil || st.Mode().Perm() != want {
					t.Fatal("mode", p, err)
				}
			}
			files, err := os.ReadDir(dir)
			if err != nil || len(files) != 1 || files[0].Name() != caFile {
				t.Fatal("unexpected files")
			}
			again, err := Open(home, "192.168.1.2:4567", true)
			if err != nil || !bytes.Equal(again.CertificateDER(), first.CertificateDER()) {
				t.Fatal("root changed on restart", err)
			}
			leaf, err := again.TLSConfig().GetCertificate(nil)
			if err != nil || leaf.Leaf.VerifyHostname("192.168.1.2") != nil {
				t.Fatal("stale listener SAN", err)
			}
			switch mode {
			case "damaged":
				err = os.WriteFile(path, []byte("private-test-marker"), 0600)
			case "missing":
				err = os.Remove(path)
			case "public":
				err = os.Chmod(path, 0644)
			case "readonly":
				err = os.Chmod(path, 0400)
			case "directory":
				err = os.Chmod(dir, 0755)
			case "file symlink", "directory symlink":
				target := path
				if mode == "directory symlink" {
					target = dir
				}
				if err = os.Rename(target, target+".old"); err == nil {
					err = os.Symlink(target+".old", target)
				}
			case "mismatch":
				ca, e := newLocalCA(home, time.Now())
				if e != nil {
					t.Fatal(e)
				}
				ca.cert, e = x509.ParseCertificate(first.CertificateDER())
				if e != nil {
					t.Fatal(e)
				}
				b, e := ca.encode()
				if e != nil {
					t.Fatal(e)
				}
				err = os.WriteFile(path, b, 0600)
			}
			if err != nil {
				t.Fatal(err)
			}
			for range 2 {
				if _, err = Open(home, address, true); err == nil || strings.Contains(err.Error(), "private-test-marker") || !strings.Contains(err.Error(), "https reset") {
					t.Fatal("unsafe CA accepted or poor diagnostic")
				}
			}
			off, err := Open(home, address, false)
			if err != nil || off.TLSConfig() != nil || len(off.CertificateDER()) != 0 {
				t.Fatal("HTTP startup failed", err)
			}
			reset, err := off.resetCA()
			if mode == "directory symlink" {
				if err == nil {
					t.Fatal("reset followed a link")
				}
				return
			}
			if err != nil || reset.Enabled || reset.Fingerprint == first.HTTPSStatus().Fingerprint {
				t.Fatal("reset failed", err)
			}
			if _, err := Open(home, address, true); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestHTTPSCustomHostConstraint(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	custom := net.ParseIP("30.12.34.56")
	ca, err := newLocalCA("custom-30x", now, custom)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := ca.encode()
	if err != nil {
		t.Fatal(err)
	}
	parsed, err := parseLocalCA(raw, now)
	if err != nil {
		t.Fatalf("parseLocalCA rejected custom host CA: %v", err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(parsed.cert)
	s := leafIssuer{ca: parsed}
	leaf, err := s.certificate(custom, now)
	if err != nil {
		t.Fatalf("certificate for 30.12.34.56: %v", err)
	}
	if _, err := leaf.Leaf.Verify(x509.VerifyOptions{Roots: roots, DNSName: "30.12.34.56", CurrentTime: now}); err != nil {
		t.Fatalf("verify 30.12.34.56: %v", err)
	}
	if _, err := s.certificate(net.ParseIP("30.12.34.57"), now); err == nil {
		t.Fatal("other 30.x host unexpectedly permitted")
	}
	if _, err := s.certificate(net.ParseIP("8.8.8.8"), now); err == nil {
		t.Fatal("public IP unexpectedly permitted")
	}
}
