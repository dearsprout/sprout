package realtime

import (
	contract "github.com/dearsprout/sprout/internal/features/voice/contract"

	"context"
	"github.com/coder/websocket"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestMediaHeartbeatDetectsMissingPong(t *testing.T) {
	for _, responds := range []bool{true, false} {
		name := "unresponsive"
		if responds {
			name = "responsive"
		}
		t.Run(name, func(t *testing.T) {
			accepted := make(chan *websocket.Conn, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				conn, err := websocket.Accept(w, r, nil)
				if err != nil {
					t.Error(err)
					return
				}
				accepted <- conn
			}))
			defer server.Close()
			ctx, cancel := context.WithTimeout(t.Context(), 4*time.Second)
			defer cancel()
			pings := make(chan struct{}, 4)
			peer, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(server.URL, "http"), &websocket.DialOptions{
				OnPingReceived: func(context.Context, []byte) bool {
					select {
					case pings <- struct{}{}:
					default:
					}
					return responds
				},
			})
			if err != nil {
				t.Fatal(err)
			}
			defer peer.CloseNow()
			socket := <-accepted
			defer socket.CloseNow()
			_ = peer.CloseRead(ctx)
			_ = socket.CloseRead(ctx)
			heartbeat, stop := context.WithCancel(ctx)
			defer stop()
			failure := mediaOutcome{contract.Ended, "client_unresponsive"}
			result := make(chan mediaOutcome, 1)
			go func() { result <- keepalive(heartbeat, socket, 10*time.Millisecond, 200*time.Millisecond, failure) }()
			if responds {
				for range 2 {
					select {
					case <-pings:
					case <-ctx.Done():
						t.Fatal("heartbeat did not send ping")
					}
				}
				stop()
			}
			select {
			case got := <-result:
				want := failure
				if responds {
					want = mediaOutcome{}
				}
				if got != want {
					t.Fatalf("heartbeat outcome = %+v, want %+v", got, want)
				}
			case <-ctx.Done():
				t.Fatal("heartbeat did not finish")
			}
		})
	}
}
