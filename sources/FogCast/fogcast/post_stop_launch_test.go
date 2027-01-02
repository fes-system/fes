package fogcast

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestExplicitLaunchFreshAdmissionDuringMonitorBackoff(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	var healths, ownerships, statuses atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			healths.Add(1)
			json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, Ready: true})
		case "/v1/kit/lease":
			ownerships.Add(1)
			json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "/v1/status":
			statuses.Add(1)
			json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	}))
	defer peer.Close()
	base, _ := url.Parse(peer.URL)
	s := newService(
		Config{
			Targets:        []TargetConfig{{Name: "kit", Enabled: true, Address: peer.URL, Agent: "secret", TargetID: id}},
			SelectedTarget: "kit",
			RequestTimeout: 2 * time.Second,
			UploadTimeout:  2 * time.Second,
		},
		Paths{},
		&fakeServiceCatalog{},
		&fakeServiceScanner{},
		&fakeServicePreparer{},
		targetclient.NewClient(base, "secret", peer.Client()),
	)
	s.resolveTarget = func(context.Context, string) ([]string, error) { return nil, nil }

	// Enter the exact 15s disconnected lookup backoff produced by a failed background probe.
	_, _ = s.connectionFailedForTarget("kit", TargetConnection{TargetID: id, Address: peer.URL}, context.DeadlineExceeded, true)
	if _, err := s.refreshTargetAdmission(context.Background()); StopStage(stopAdmissionError(err)) != "admission_backoff" || healths.Load() != 0 {
		t.Fatalf("background admission did not respect backoff: err=%v healths=%d", err, healths.Load())
	}

	health, err := s.refreshLaunchAdmission(context.Background())
	if err != nil || !health.Ready || healths.Load() != 1 || ownerships.Load() != 1 || statuses.Load() != 1 {
		t.Fatalf("refreshLaunchAdmission health=%+v err=%v healths=%d ownerships=%d statuses=%d", health, err, healths.Load(), ownerships.Load(), statuses.Load())
	}
}

func TestPostStopLaunchAdmissionWaitsForTransientMenuReload(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	var healthCalls atomic.Int32
	peer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			if healthCalls.Add(1) <= 2 {
				time.Sleep(850 * time.Millisecond)
			}
			json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, Ready: true})
		case "/v1/kit/lease":
			json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "/v1/status":
			json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.Error(w, "unexpected", http.StatusInternalServerError)
		}
	}))
	defer peer.Close()
	base, _ := url.Parse(peer.URL)
	s := newService(
		Config{
			Targets:        []TargetConfig{{Name: "kit", Enabled: true, Address: peer.URL, Agent: "secret", TargetID: id}},
			SelectedTarget: "kit",
			RequestTimeout: 5 * time.Second,
			UploadTimeout:  5 * time.Second,
		},
		Paths{},
		&fakeServiceCatalog{},
		&fakeServiceScanner{},
		&fakeServicePreparer{},
		targetclient.NewClient(base, "secret", peer.Client()),
	)
	s.resolveTarget = func(context.Context, string) ([]string, error) { return nil, nil }

	// Without a recent Stop, a single transient timeout returns immediately.
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if _, err := s.refreshLaunchAdmission(ctx); err == nil {
		t.Fatal("expected immediate failure without recent stop")
	}
	if calls := healthCalls.Load(); calls != 2 {
		// probeTarget makes one direct call + one empty-browse recheck.
		t.Fatalf("expected 2 health attempts (direct+recheck), got %d", calls)
	}

	// After a Stop on this target, launch admission retries transient failures and succeeds.
	healthCalls.Store(0)
	s.executionMu.Lock()
	s.noteTargetStopLocked("kit")
	s.executionMu.Unlock()
	health, err := s.refreshLaunchAdmission(ctx)
	if err != nil || !health.Ready || healthCalls.Load() < 3 {
		t.Fatalf("post-stop launch admission health=%+v err=%v calls=%d", health, err, healthCalls.Load())
	}
}
