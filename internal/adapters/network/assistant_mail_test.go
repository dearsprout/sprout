package network

import (
	"context"
	"errors"
	"net/netip"
	"testing"
)

func TestAssistantMailboxCustomPortStillRequiresPublicHost(t *testing.T) {
	r, err := New(Config{})
	if err != nil {
		t.Fatal(err)
	}
	lookups := 0
	r.lookup = func(context.Context, string, string) ([]netip.Addr, error) {
		lookups++
		return []netip.Addr{netip.MustParseAddr("10.1.2.3")}, nil
	}
	for _, endpoint := range []string{"127.0.0.1:993", "[::1]:465", "mail.local:993", "imap.example.org:0", "smtp.example.org:65536", "imap.example.org:1993"} {
		if _, err := r.DialAssistantMail(t.Context(), "tcp", endpoint); !errors.Is(err, ErrAddressBlocked) {
			t.Fatalf("%s: %v", endpoint, err)
		}
	}
	if lookups != 1 {
		t.Fatal("unexpected DNS requests", lookups)
	}
	if _, err := r.DialMail(t.Context(), "tcp", "imap.example.org:1993"); !errors.Is(err, ErrAddressBlocked) || lookups != 1 {
		t.Fatal("changed connector restrictions", err, lookups)
	}
}
