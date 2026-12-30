package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"context"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

func TestProxyScopeRevokesOldConnectionsAndDials(t *testing.T) {
	scope := newProxyScope()
	defer scope.close()
	client, peer := net.Pipe()
	defer peer.Close()
	live, err := scope.dial(t.Context(), "https", "second.test:443", func(context.Context, string) (net.Conn, error) {
		return client, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	dialStarted := make(chan struct{})
	dialDone := make(chan error, 1)
	go func() {
		_, err := scope.dial(t.Context(), "https", "third.test:443", func(ctx context.Context, _ string) (net.Conn, error) {
			close(dialStarted)
			<-ctx.Done()
			return nil, ctx.Err()
		})
		dialDone <- err
	}()
	<-dialStarted
	scope.seal()
	select {
	case err := <-dialDone:
		if !errors.Is(err, browsercontract.ErrBlocked) {
			t.Fatalf("previous dial returned %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("previous dial was not cancelled")
	}
	_ = peer.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := peer.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("previous TLS tunnel was not closed: %v", err)
	}
	if scope.allows("https", "first.test:443") || scope.allows("https", "second.test:443") {
		t.Fatal("sealed proxy admitted a destination before the document switched")
	}
	scope.setOrigin("https://first.test")
	for _, request := range [][2]string{{"https", "second.test:443"}, {"http", "first.test:80"}, {"https", "first.test:8443"}} {
		if !scope.allows(request[0], request[1]) {
			t.Fatalf("public page resource was denied %v", request)
		}
	}
	if !scope.allows("https", "first.test:443") {
		t.Fatal("approved site denied")
	}
	scope.seal()
	scope.setOrigin("https://first.test")
	if !scope.hasOrigin("https://first.test") || !scope.allows("https", "first.test:443") {
		t.Fatal("approved site remained sealed after reapplying the same origin")
	}
	scope.setOrigin("")
	if !scope.allows("https", "second.test:443") {
		t.Fatal("manual mode did not restore ordinary HTTPS")
	}
}

func TestProxyScopeAdoptionPreservesConnectionsAndDials(t *testing.T) {
	scope := newProxyScope()
	defer scope.close()
	scope.setOrigin("https://source.test")
	client, peer := net.Pipe()
	defer peer.Close()
	live, err := scope.dial(t.Context(), "https", "cdn.test:443", func(context.Context, string) (net.Conn, error) { return client, nil })
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	revoked := scope.revocation()
	if err = scope.adoptOrigin("https://destination.test"); err != nil {
		t.Fatal(err)
	}
	select {
	case <-revoked:
		t.Fatal("adoption revoked current document")
	default:
	}
	written := make(chan error, 1)
	go func() { _, err := peer.Write([]byte("x")); written <- err }()
	live.SetReadDeadline(time.Now().Add(time.Second))
	buf := make([]byte, 1)
	if _, err = io.ReadFull(live, buf); err != nil || string(buf) != "x" {
		t.Fatalf("adoption interrupted stream: %v", err)
	}
	if err = <-written; err != nil {
		t.Fatal(err)
	}
	scope.seal()
	if err = scope.adoptOrigin("https://destination.test"); !errors.Is(err, browsercontract.ErrUnavailable) {
		t.Fatalf("adopt reopened sealed scope: %v", err)
	}
	select {
	case <-revoked:
	default:
		t.Fatal("actual revocation not delivered")
	}
}
