package chromium

import (
	browsercontract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
)

import (
	"encoding/binary"
	"errors"
	"net"
	"net/netip"
	"slices"
	"strings"
	"testing"
)

func TestBrowserDNSChecksEveryAnswer(t *testing.T) {
	dns, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		var buf [512]byte
		for {
			n, sender, err := dns.ReadFromUDP(buf[:])
			if err != nil {
				return
			}
			if reply := browserDNSReply(buf[:n]); reply != nil {
				_, _ = dns.WriteToUDP(reply, sender)
			}
		}
	}()
	t.Cleanup(func() {
		_ = dns.Close()
		<-done
	})

	if browserResolver(netip.AddrPort{}) != net.DefaultResolver {
		t.Fatal("unset DNS should use the system resolver")
	}
	network := egress{resolver: browserResolver(dns.LocalAddr().(*net.UDPAddr).AddrPort())}
	addresses, err := network.addresses(t.Context(), "public.example")
	if err != nil || !slices.Equal(addresses, []netip.Addr{netip.MustParseAddr("1.1.1.1")}) {
		t.Fatalf("custom DNS returned %v, %v", addresses, err)
	}
	for _, host := range []string{"private.example", "mixed.example", "synthetic.example", "127.0.0.1"} {
		if conn, err := network.dial(t.Context(), net.JoinHostPort(host, "443")); !errors.Is(err, browsercontract.ErrBlocked) {
			if conn != nil {
				_ = conn.Close()
			}
			t.Errorf("dial %s: got %v, want blocked", host, err)
		}
	}
}

// browserDNSReply responds to the test resolver's single uncompressed DNS
// question. Hosts that only have IPv4 answers get an empty AAAA response.
func browserDNSReply(query []byte) []byte {
	if len(query) < 17 {
		return nil
	}
	pos := 12
	var labels []string
	for pos < len(query) && query[pos] != 0 {
		n := int(query[pos])
		if n > 63 || pos+1+n >= len(query) {
			return nil
		}
		labels = append(labels, string(query[pos+1:pos+1+n]))
		pos += 1 + n
	}
	pos++
	if pos+4 > len(query) {
		return nil
	}
	reply := append([]byte(nil), query[:pos+4]...)
	binary.BigEndian.PutUint16(reply[2:4], 0x8180)
	clear(reply[6:12])
	qtype := binary.BigEndian.Uint16(query[pos : pos+2])
	var records []string
	if qtype == 1 {
		switch strings.Join(labels, ".") {
		case "public.example":
			records = []string{"1.1.1.1"}
		case "private.example":
			records = []string{"192.168.1.1"}
		case "mixed.example":
			records = []string{"1.1.1.1", "127.0.0.1"}
		case "synthetic.example":
			records = []string{"198.18.0.113"}
		}
	}
	binary.BigEndian.PutUint16(reply[6:8], uint16(len(records)))
	for _, record := range records {
		ip := netip.MustParseAddr(record).As4()
		reply = append(reply, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 0, 0, 4)
		reply = append(reply, ip[:]...)
	}
	return reply
}
