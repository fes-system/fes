package targetclient

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

// silentKit answers lease requests in memory, so the renewal loop runs on
// synctest's clock. Between silentFrom and silentUntil it answers nothing.
type silentKit struct {
	start                   time.Time
	silentFrom, silentUntil time.Duration
	refuseRenewals          bool
	claims, renewals        atomic.Int32
}

func (k *silentKit) RoundTrip(r *http.Request) (*http.Response, error) {
	status, body := http.StatusOK, `{"status":{"state":"held","generation":"one","expires_in_ms":90000},"token":"secret"}`
	switch r.URL.Path {
	case "/v1/kit/claim", "/v1/kit/local/claim":
		k.claims.Add(1)
	case "/v1/kit/renew":
		k.renewals.Add(1)
		if since := time.Since(k.start); since >= k.silentFrom && since < k.silentUntil {
			select {
			case <-r.Context().Done():
				return nil, r.Context().Err()
			case <-time.After(k.silentUntil - since):
			}
		}
		if k.refuseRenewals {
			status, body = http.StatusForbidden, `{"error":{"code":"KIT_LEASE_REQUIRED","message":"KIT_LEASE_REQUIRED"}}`
		}
	default:
		return nil, errors.New("unexpected request " + r.URL.Path)
	}
	return &http.Response{StatusCode: status, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
}

func (k *silentKit) claim(t *testing.T, local bool) *KitLease {
	t.Helper()
	k.start = time.Now()
	base, _ := url.Parse("http://kit.invalid")
	client := &http.Client{Transport: k}
	lease := NewKitLease(base, "bearer", client, "test", "game")
	if local {
		lease = NewLocalKitLease(base, "bearer", client)
	}
	if err := authorizeLaunch(lease, true); err != nil {
		t.Fatal(err)
	}
	return lease
}

func authorizeLaunch(lease *KitLease, acquire bool) error {
	request, _ := http.NewRequest(http.MethodPost, "http://kit.invalid/v1/launch", nil)
	return lease.Authorize(request, acquire)
}

// stopRenewing ends the renewal loop so the synctest bubble can finish.
func stopRenewing(lease *KitLease) {
	lease.mu.Lock()
	defer lease.mu.Unlock()
	lease.invalidateLocked()
}

func TestKitLeaseSurvivesASilentKit(t *testing.T) {
	for name, local := range map[string]bool{"remote": false, "local": true} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				kit := &silentKit{silentFrom: 19 * time.Second, silentUntil: 43 * time.Second}
				lease := kit.claim(t, local)
				defer stopRenewing(lease)
				time.Sleep(47 * time.Second)
				synctest.Wait()
				// Unanswered at 20, 28 and 36 seconds, answered at 44.
				if kit.renewals.Load() != 4 {
					t.Fatalf("renewals = %d, want 4", kit.renewals.Load())
				}
				// Past the first grant's 90 seconds only a renewal keeps it.
				time.Sleep(60 * time.Second)
				if err := authorizeLaunch(lease, false); err != nil {
					t.Fatalf("lease lost to a silent kit: %v", err)
				}
				if kit.claims.Load() != 1 {
					t.Fatalf("claims = %d, want 1", kit.claims.Load())
				}
			})
		})
	}
}

func TestKitLeaseEndsWhenTheKitStaysSilent(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kit := &silentKit{silentFrom: 19 * time.Second, silentUntil: time.Hour}
		lease := kit.claim(t, false)
		defer stopRenewing(lease)
		time.Sleep(89 * time.Second)
		if err := authorizeLaunch(lease, false); err != nil {
			t.Fatalf("lease ended before its confirmed expiry: %v", err)
		}
		time.Sleep(11 * time.Second)
		synctest.Wait()
		renewals := kit.renewals.Load()
		if err := authorizeLaunch(lease, true); !errors.Is(err, ErrKitLeaseLost) {
			t.Fatalf("expired lease authorized a launch: %v", err)
		}
		time.Sleep(time.Minute)
		if lease.Held() || kit.renewals.Load() != renewals || kit.claims.Load() != 1 {
			t.Fatalf("held=%v renewals=%d (was %d) claims=%d", lease.Held(), kit.renewals.Load(), renewals, kit.claims.Load())
		}
	})
}

func TestKitLeaseRefusalAfterSilenceEndsItAtOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		kit := &silentKit{silentFrom: 19 * time.Second, silentUntil: 26 * time.Second, refuseRenewals: true}
		lease := kit.claim(t, false)
		defer stopRenewing(lease)
		time.Sleep(27 * time.Second)
		if !lease.Held() {
			t.Fatal("unanswered renewal dropped the lease")
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if lease.Held() || kit.renewals.Load() != 2 {
			t.Fatalf("held=%v renewals=%d after the refusal", lease.Held(), kit.renewals.Load())
		}
	})
}

// A reply whose body never arrives is a late answer, not a malformed one.
func TestKitLeaseKeepsTheGrantWhenAReplyStalls(t *testing.T) {
	var stall atomic.Bool
	lease, _ := newHeldKitLease(t, func(w http.ResponseWriter, r *http.Request) {
		if stall.Load() && r.URL.Path == "/v1/kit/renew" {
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-r.Context().Done()
			return
		}
		_, _ = io.WriteString(w, `{"status":{"state":"held","generation":"one","expires_in_ms":60000},"token":"secret"}`)
	})
	stall.Store(true)
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if retry := lease.renew(ctx); !retry || !lease.Held() {
		t.Fatalf("retry=%v held=%v", retry, lease.Held())
	}
}
