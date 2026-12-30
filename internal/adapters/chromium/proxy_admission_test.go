package chromium

import (
	"context"
	"errors"
	contract "github.com/dearsprout/sprout/internal/capabilities/browser/contract"
	"testing"
	"testing/synctest"
	"time"
)

func TestProxyAdmissionQueuesAndBoundsBurst(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		a := newProxyAdmission(1, 1)
		scope := newProxyScope()
		defer scope.close()
		first, err := a.acquire(t.Context(), scope.revocation())
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() {
			release, err := a.acquire(t.Context(), scope.revocation())
			if release != nil {
				release()
			}
			done <- err
		}()
		synctest.Wait()
		if len(a.admitted) != 2 {
			t.Fatal("second request did not wait")
		}
		if _, err = a.acquire(t.Context(), scope.revocation()); !errors.Is(err, errProxyQueueFull) {
			t.Fatalf("unbounded queue: %v", err)
		}
		first()
		synctest.Wait()
		if err = <-done; err != nil {
			t.Fatal(err)
		}
		if len(a.active) != 0 || len(a.admitted) != 0 {
			t.Fatal("slots leaked")
		}
	})
}

func TestProxyAdmissionCancellationAndRevocation(t *testing.T) {
	for _, mode := range []string{"cancel", "revoke", "deadline"} {
		t.Run(mode, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				a := newProxyAdmission(1, 1)
				scope := newProxyScope()
				defer scope.close()
				first, err := a.acquire(t.Context(), scope.revocation())
				if err != nil {
					t.Fatal(err)
				}
				defer first()
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				if mode == "deadline" {
					var stop context.CancelFunc
					ctx, stop = context.WithTimeout(ctx, time.Second)
					defer stop()
				}
				done := make(chan error, 1)
				old := scope.revocation()
				go func() {
					release, err := a.acquire(ctx, old)
					if release != nil {
						release()
					}
					done <- err
				}()
				synctest.Wait()
				expected := context.Canceled
				switch mode {
				case "cancel":
					cancel()
				case "revoke":
					scope.seal()
					scope.setOrigin("https://next.test")
					expected = contract.ErrBlocked
				case "deadline":
					expected = context.DeadlineExceeded
				}
				if err = <-done; !errors.Is(err, expected) {
					t.Fatalf("got %v want %v", err, expected)
				}
				if len(a.admitted) != 1 {
					t.Fatal("waiter leaked admission")
				}
			})
		})
	}
}
