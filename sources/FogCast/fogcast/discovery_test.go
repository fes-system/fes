package fogcast

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/host"
	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestConfiguredTargetObservationsHonorDeadlineDuringLeaseOperation(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	for _, observation := range []string{"health", "status", "discovery timeout"} {
		t.Run(observation, func(t *testing.T) {
			entered := make(chan struct{})
			release := make(chan struct{})
			var unblock sync.Once
			var healthCalls atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/health":
					healthCalls.Add(1)
					_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "same", Ready: true})
				case "POST /v1/kit/local/resume":
					close(entered)
					<-release
					http.Error(w, "unavailable", http.StatusServiceUnavailable)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			defer unblock.Do(func() { close(release) })
			base, err := url.Parse(srv.URL)
			if err != nil {
				t.Fatal(err)
			}
			lease := targetclient.NewLocalKitLease(base, "secret", srv.Client())
			client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(lease)
			service := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: 5 * time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
			service.kitHost = true
			previous := TargetConnection{State: "active", TargetID: id, Address: srv.URL, BootID: "same"}
			service.connection = previous
			service.targetConnections = map[string]targetConnectionState{"kit": {connection: previous}}
			operationDone := make(chan error, 1)
			go func() { operationDone <- lease.Acquire(context.Background()) }()
			select {
			case <-entered:
			case <-time.After(time.Second):
				t.Fatal("lease operation did not reach server")
			}
			timeout := 50 * time.Millisecond
			if observation == "discovery timeout" {
				timeout = 6 * time.Second
			}
			ctx, cancel := context.WithTimeout(context.Background(), timeout)
			defer cancel()
			result := make(chan error, 1)
			go func() {
				if observation != "status" {
					_, err := service.Health(ctx)
					result <- err
				} else {
					_, err := service.Status(ctx)
					result <- err
				}
			}()
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("observation succeeded without reading lease state")
				}
			case <-time.After(5 * time.Second):
				t.Fatal("observation outlived its deadline while lease operation was blocked")
			}
			if healthCalls.Load() == 0 {
				t.Fatal("configured-target discovery did not probe health")
			}
			service.connectionMu.Lock()
			got, failures, next := service.connection, service.lookupFailures, service.nextLookup
			service.connectionMu.Unlock()
			if observation == "discovery timeout" {
				if got.State != "disconnected" || failures != 1 || next.IsZero() {
					t.Fatalf("discovery timeout did not record failure: %+v failures=%d next=%v", got, failures, next)
				}
			} else if got.State != "active" || failures != 0 || !next.IsZero() {
				t.Fatalf("canceled observation changed connection: %+v failures=%d next=%v", got, failures, next)
			}
			unblock.Do(func() { close(release) })
			select {
			case <-operationDone:
			case <-time.After(time.Second):
				t.Fatal("lease operation did not finish")
			}
		})
	}
}

func TestCanceledDiscoveryAfterRebootInvalidatesGrant(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	releaseEntered, unblockRelease, healthRead := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var unblock sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/health":
			close(healthRead)
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "new", Ready: true})
		case "POST /v1/kit/local/resume":
			_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "old", Status: kitlease.Status{State: "held", Generation: "one", ExpiresInMS: 60000}})
		case "POST /v1/kit/release":
			close(releaseEntered)
			<-unblockRelease
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer unblock.Do(func() { close(unblockRelease) })
	base, _ := url.Parse(srv.URL)
	lease := targetclient.NewLocalKitLease(base, "secret", srv.Client())
	if err := lease.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(lease)
	service := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: 5 * time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	service.kitHost = true
	previous := TargetConnection{State: "active", TargetID: id, Address: srv.URL, BootID: "old"}
	service.connection = previous
	service.targetConnections = map[string]targetConnectionState{"kit": {connection: previous}}
	releaseDone := make(chan error, 1)
	go func() { releaseDone <- lease.Release(context.Background()) }()
	select {
	case <-releaseEntered:
	case <-time.After(time.Second):
		t.Fatal("release did not reach server")
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := service.Health(ctx); done <- err }()
	select {
	case <-healthRead:
	case <-time.After(time.Second):
		t.Fatal("health did not reach server")
	}
	// Wait until discovery has observed the new boot before canceling.
	deadline := time.After(time.Second)
	for service.TargetConnection().State != "connecting" {
		select {
		case <-deadline:
			t.Fatal("reboot was not observed")
		case <-time.After(time.Millisecond):
		}
	}
	cancel()
	select {
	case <-done:
		t.Fatal("reboot returned before stale grant was invalidated")
	default:
	}
	unblock.Do(func() { close(unblockRelease) })
	<-releaseDone
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled discovery succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("discovery did not finish after release")
	}
	if client.HasKitGrant() || service.TargetConnection().State != "connecting" {
		t.Fatal("reboot cancellation retained stale authority or restored active connection")
	}
}

func TestCanceledDiscoveryAfterHealthStillInvalidatesReboot(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	for _, configuredID := range []bool{true, false} {
		name := "address only"
		if configuredID {
			name = "configured identity"
		}
		t.Run(name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.Method + " " + r.URL.Path {
				case "GET /v1/health":
					_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "new", Ready: true})
				case "POST /v1/kit/local/resume":
					_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "old", Status: kitlease.Status{State: "held", Generation: "one", ExpiresInMS: 60000}})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			base, _ := url.Parse(srv.URL)
			lease := targetclient.NewLocalKitLease(base, "secret", srv.Client())
			if err := lease.Acquire(context.Background()); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			httpClient := *srv.Client()
			httpClient.Transport = healthCancelTransport{base: httpClient.Transport, cancel: cancel}
			client := targetclient.NewClient(base, "secret", &httpClient).WithKitLease(lease)
			targetID := ""
			if configuredID {
				targetID = id
			}
			service := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: targetID, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: 5 * time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
			service.kitHost = true
			previous := TargetConnection{State: "active", TargetID: targetID, Address: srv.URL, BootID: "old"}
			service.connection = previous
			service.targetConnections = map[string]targetConnectionState{"kit": {connection: previous}}
			service.plays["kit"] = targetPlay{execution: ExecutionFPGANative, gameID: "old-game"}
			_, err := service.Health(ctx)
			if !errors.Is(err, context.Canceled) {
				t.Fatalf("health error = %v, want canceled", err)
			}
			if client.HasKitGrant() || service.TargetConnection().State != "connecting" {
				t.Fatal("new boot retained old grant or active connection")
			}
			if _, ok := service.plays["kit"]; ok {
				t.Fatal("new boot retained old play")
			}
		})
	}
}

type healthCancelTransport struct {
	base   http.RoundTripper
	cancel context.CancelFunc
}

func (t healthCancelTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := t.base.RoundTrip(r)
	if err == nil && r.URL.Path == "/v1/health" {
		response.Body = &healthCancelBody{ReadCloser: response.Body, cancel: t.cancel}
	}
	return response, err
}

type healthCancelBody struct {
	io.ReadCloser
	cancel context.CancelFunc
	once   sync.Once
}

func (b *healthCancelBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.once.Do(b.cancel)
	}
	return n, err
}

func TestCanceledAddressOnlyDiscoveryKeepsChangedGrantDisconnected(t *testing.T) {
	ownershipEntered, finishOwnership := make(chan struct{}), make(chan struct{})
	releaseEntered, finishRelease, ownershipRead := make(chan struct{}), make(chan struct{}), make(chan struct{})
	var ownershipOnce, releaseOnce sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/health":
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", BootID: "same", Ready: true})
		case "GET /v1/status":
			_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateActive})
		case "POST /v1/kit/local/resume":
			_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "old", Status: kitlease.Status{State: "held", Generation: "one", ExpiresInMS: 60000}})
		case "GET /v1/kit/lease":
			close(ownershipEntered)
			<-finishOwnership
			_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "held", Generation: "two"})
		case "POST /v1/kit/release":
			close(releaseEntered)
			<-finishRelease
			http.Error(w, "unavailable", http.StatusServiceUnavailable)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	defer ownershipOnce.Do(func() { close(finishOwnership) })
	defer releaseOnce.Do(func() { close(finishRelease) })
	base, _ := url.Parse(srv.URL)
	httpClient := *srv.Client()
	httpClient.Transport = ownershipSignalTransport{base: httpClient.Transport, read: ownershipRead}
	lease := targetclient.NewLocalKitLease(base, "secret", &httpClient)
	if err := lease.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	client := targetclient.NewClient(base, "secret", &httpClient).WithKitLease(lease)
	service := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: 5 * time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	service.kitHost = true
	previous := TargetConnection{State: "active", Address: srv.URL, BootID: "same"}
	service.connection = previous
	service.targetConnections = map[string]targetConnectionState{"kit": {connection: previous}}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := service.Health(ctx); done <- err }()
	select {
	case <-ownershipEntered:
	case <-time.After(time.Second):
		t.Fatal("ownership read did not reach server")
	}
	releaseDone := make(chan error, 1)
	go func() { releaseDone <- lease.Release(context.Background()) }()
	select {
	case <-releaseEntered:
	case <-time.After(time.Second):
		t.Fatal("release did not reach server")
	}
	ownershipOnce.Do(func() { close(finishOwnership) })
	select {
	case <-ownershipRead:
	case <-time.After(time.Second):
		t.Fatal("ownership response was not read")
	}
	cancel()
	releaseOnce.Do(func() { close(finishRelease) })
	<-releaseDone
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("canceled discovery succeeded")
		}
	case <-time.After(time.Second):
		t.Fatal("discovery did not finish after release")
	}
	if client.HasKitGrant() || service.TargetConnection().State != "connecting" {
		t.Fatal("changed generation retained stale authority or restored active connection")
	}
}

func TestAddressOnlyDiscoveryRefreshesStatusAfterGrantLoss(t *testing.T) {
	var statusCalls atomic.Int32
	var resumeCalls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/health":
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", BootID: "same", Ready: true})
		case "GET /v1/status":
			state := protocol.StateIdle
			if statusCalls.Add(1) == 1 {
				state = protocol.StateActive
			}
			_ = json.NewEncoder(w).Encode(protocol.Status{State: state})
		case "POST /v1/kit/local/resume":
			if resumeCalls.Add(1) == 1 {
				_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "old", Status: kitlease.Status{State: "held", Generation: "one", ExpiresInMS: 60000}})
			} else {
				w.WriteHeader(http.StatusForbidden)
				_, _ = io.WriteString(w, `{"error":{"code":"KIT_LEASE_REQUIRED","message":"KIT_LEASE_REQUIRED"}}`)
			}
		case "GET /v1/kit/lease":
			_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	lease := targetclient.NewLocalKitLease(base, "secret", srv.Client())
	if err := lease.Acquire(context.Background()); err != nil {
		t.Fatal(err)
	}
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(lease)
	service := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: 5 * time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	service.kitHost = true
	previous := TargetConnection{State: "active", Address: srv.URL, BootID: "same"}
	service.connection = previous
	service.targetConnections = map[string]targetConnectionState{"kit": {connection: previous}}
	if _, err := service.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := service.TargetConnection().State; got != "ready" || statusCalls.Load() != 2 || client.HasKitGrant() {
		t.Fatalf("connection=%q status calls=%d grant=%v", got, statusCalls.Load(), client.HasKitGrant())
	}
}

type ownershipSignalTransport struct {
	base http.RoundTripper
	read chan struct{}
}

func (t ownershipSignalTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	response, err := t.base.RoundTrip(r)
	if err == nil && r.URL.Path == "/v1/kit/lease" {
		response.Body = &ownershipSignalBody{ReadCloser: response.Body, read: t.read}
	}
	return response, err
}

type ownershipSignalBody struct {
	io.ReadCloser
	read chan struct{}
	once sync.Once
}

func (b *ownershipSignalBody) Read(p []byte) (int, error) {
	n, err := b.ReadCloser.Read(p)
	if err == io.EOF {
		b.once.Do(func() { close(b.read) })
	}
	return n, err
}

func TestActiveConnectionRefreshPublishesCompletedObservations(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	const replacementID = "3aa1b84f-17b5-41f7-9fc7-f91bc4e8814a"
	for _, tc := range []struct {
		name, blockPath, during                                  string
		first, newIdentity, reboot, leaseLoss, addressOnly, fail bool
	}{
		{name: "health", blockPath: "/v1/health", during: "active"},
		{name: "ownership", blockPath: "/v1/kit/lease", during: "active"},
		{name: "status", blockPath: "/v1/status", during: "active"},
		{name: "address-only status", blockPath: "/v1/status", during: "active", addressOnly: true},
		{name: "first connection", blockPath: "/v1/health", during: "connecting", first: true},
		{name: "configured identity changed", blockPath: "/v1/health", during: "connecting", newIdentity: true},
		{name: "new boot observed", blockPath: "/v1/kit/lease", during: "connecting", reboot: true},
		{name: "address-only new boot observed", blockPath: "/v1/status", during: "connecting", reboot: true, addressOnly: true},
		{name: "owned lease lost", blockPath: "/v1/status", during: "connecting", leaseLoss: true},
		{name: "failed refresh", blockPath: "/v1/health", during: "active", fail: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var refresh atomic.Bool
			entered, release := make(chan struct{}), make(chan struct{})
			var enteredOnce, releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet && !(tc.leaseLoss && !refresh.Load() && r.URL.Path == "/v1/kit/claim") {
					t.Errorf("observation performed mutation: %s %s", r.Method, r.URL.Path)
				}
				second := refresh.Load()
				if second && r.URL.Path == tc.blockPath {
					enteredOnce.Do(func() { close(entered) })
					select {
					case <-release:
					case <-r.Context().Done():
						return
					}
				}
				switch r.URL.Path {
				case "/v1/health":
					if second && tc.fail {
						http.Error(w, "offline", http.StatusServiceUnavailable)
						return
					}
					targetID, boot := id, "original-boot"
					if second && tc.newIdentity {
						targetID = replacementID
					}
					if second && tc.reboot {
						boot = "new-boot"
					}
					_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: targetID, BootID: boot, Ready: tc.leaseLoss})
				case "/v1/kit/lease":
					ownership := targetclient.KitOwnership{State: "free"}
					if tc.leaseLoss && !second {
						ownership = targetclient.KitOwnership{State: "held", Generation: "original-grant"}
					}
					_ = json.NewEncoder(w).Encode(ownership)
				case "/v1/kit/claim":
					_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "own-token", Status: kitlease.Status{State: "held", Generation: "original-grant", ExpiresInMS: 60000}})
				case "/v1/status":
					status := protocol.Status{State: protocol.StateActive}
					if tc.leaseLoss && second {
						status.State = protocol.StateIdle
					}
					_ = json.NewEncoder(w).Encode(status)
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			defer unblock()
			base, _ := url.Parse(srv.URL)
			client := targetclient.NewClient(base, "secret", srv.Client())
			if tc.leaseLoss {
				lease := targetclient.NewKitLease(base, "secret", srv.Client(), "host", "test")
				client.WithKitLease(lease)
				req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, nil)
				if err := lease.Authorize(req, true); err != nil {
					t.Fatal(err)
				}
			}
			targetID := id
			if tc.addressOnly {
				targetID = ""
			}
			s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: targetID, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
			// Never discover another endpoint when exercising a failed probe.
			s.resolveTarget = func(context.Context, string) ([]string, error) { return nil, errors.New("offline") }
			if !tc.first {
				if _, err := s.Health(context.Background()); err != nil || s.TargetConnection().State != "active" {
					t.Fatalf("initial verified connection = %+v, %v", s.TargetConnection(), err)
				}
			}
			previous := s.TargetConnection()
			if tc.newIdentity {
				s.targetMu.Lock()
				s.targets[0].TargetID = replacementID
				s.targetMu.Unlock()
			}
			refresh.Store(true)
			done := make(chan error, 1)
			go func() { _, err := s.Health(context.Background()); done <- err }()
			select {
			case <-entered:
			case <-time.After(5 * time.Second):
				t.Fatal("refresh did not reach controlled probe")
			}
			// GET /api/v1/session reads this independently cached connection
			// after its status observation; it must not expose probe progress.
			during := s.TargetConnection()
			if during.State != tc.during {
				t.Errorf("blocked refresh published %+v; want %s", during, tc.during)
			}
			if tc.during == "active" && during != previous {
				t.Errorf("blocked refresh replaced the completed observation: %+v != %+v", during, previous)
			}
			unblock()
			select {
			case err := <-done:
				if (err != nil) != tc.fail {
					t.Fatalf("refresh error = %v; want failure %v", err, tc.fail)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("refresh did not finish")
			}
			got := s.TargetConnection()
			if tc.fail {
				if got.State != "disconnected" || got.Message == "" {
					t.Fatalf("failed refresh retained active observation: %+v", got)
				}
			} else {
				want := "active"
				if tc.leaseLoss {
					want = "ready"
					if got.leaseOwned || client.HasKitGrant() {
						t.Fatalf("lost grant retained: %+v", got)
					}
				}
				if got.State != want || tc.reboot && got.BootID != "new-boot" || tc.newIdentity && got.TargetID != replacementID {
					t.Fatalf("completed refresh = %+v", got)
				}
			}
			if named := s.TargetConnectionForName("kit"); named != got {
				t.Fatalf("named completed observation = %+v; want %+v", named, got)
			}
		})
	}
}

func TestMonitorLeaseLossConcurrentRemoteInputAttachNoDeadlock(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "same", Ready: true})
		case "/v1/kit/lease":
			_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "/v1/status":
			_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(targetclient.NewKitLease(base, "secret", srv.Client(), "host", "test"))
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.connection = TargetConnection{State: "ready", Address: srv.URL, TargetID: id, BootID: "same", leaseOwned: true, leaseGeneration: "old"}
	attachStarted := make(chan struct{})
	resetStarted := make(chan struct{})
	input, err := host.NewRemoteInput(host.RemoteInputConfig{Starter: host.BridgeStarterFunc(func(ctx context.Context, spec host.BridgeSpec) (host.BridgeHandle, error) {
		close(attachStarted) // Attach holds RemoteInput.mu while Start runs.
		<-resetStarted
		_ = s.KitLeaseForTarget("kit") // The real bridge Dial makes this same call.
		return nil, errors.New("test bridge stopped")
	})})
	if err != nil {
		t.Fatal(err)
	}
	s.SetTargetReset(func(string) { close(resetStarted); input.Invalidate() })
	attachDone := make(chan struct{})
	go func() { _ = input.Attach(context.Background(), "fes.pong"); close(attachDone) }()
	select {
	case <-attachStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("attach did not start")
	}
	monitorDone := make(chan error, 1)
	go func() { _, err := s.Health(context.Background()); monitorDone <- err }()
	select {
	case err := <-monitorDone:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("monitor deadlocked with remote input attach")
	}
	select {
	case <-attachDone:
	case <-time.After(5 * time.Second):
		t.Fatal("attach did not finish")
	}
}

func TestMonitorOwnLaunchGrantDoesNotInvalidateSession(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "same", Ready: true})
		case "/v1/kit/lease":
			_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "held", Generation: "new"})
		case "/v1/kit/claim":
			_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "own-token", Status: kitlease.Status{State: "held", Generation: "new", ExpiresInMS: 60000}})
		case "/v1/status":
			_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateActive})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	lease := targetclient.NewKitLease(base, "secret", srv.Client(), "host", "test")
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(lease)
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.connection = TargetConnection{State: "ready", Address: srv.URL, TargetID: id, BootID: "same", leaseOwned: true, leaseGeneration: "old"}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, nil)
	if err := lease.Authorize(req, true); err != nil {
		t.Fatal(err)
	}
	s.plays["kit"] = targetPlay{execution: ExecutionFPGANative, gameID: "current", system: "fpga_native"}
	invalidations := 0
	s.SetTargetReset(func(string) { invalidations++ })
	if _, err := s.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if invalidations != 0 || len(s.PlaySessions()) != 1 || !client.HasKitGrant() {
		t.Fatalf("own grant invalidated: resets=%d plays=%+v held=%v", invalidations, s.PlaySessions(), client.HasKitGrant())
	}
}

func TestNamedSiblingBootChangeResetsOnlyThatTargetsInput(t *testing.T) {
	const kit2ID = "3aa1b84f-17b5-41f7-9fc7-f91bc4e8814a"
	var boot atomic.Value
	boot.Store("boot-before")
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: kit2ID, BootID: boot.Load().(string), Ready: true})
		case "/v1/kit/lease":
			_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "/v1/status":
			_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	kit2 := targetclient.NewClient(base, "kit2-secret", srv.Client()).WithKitLease(
		targetclient.NewKitLease(base, "kit2-secret", srv.Client(), "host", "test"),
	)
	dev := &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateActive}}
	service := newService(Config{
		Targets: []TargetConfig{
			{Name: "dev", TargetID: "4a6fb044-1fca-40ef-93ee-e6a9bb4ce56b", Enabled: true, Address: "http://dev.invalid"},
			{Name: "kit2", TargetID: kit2ID, Enabled: true, Address: srv.URL, Agent: "kit2-secret"},
		},
		SelectedTarget: "dev", RequestTimeout: time.Second,
	}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, dev,
		withTargetClientFactory(func(target TargetConfig) (serviceClient, error) {
			if target.Name == "kit2" {
				return kit2, nil
			}
			return nil, errors.New("unexpected target factory request")
		}),
	)
	service.executionMu.Lock()
	service.activeTarget = "dev"
	service.activeExecution = ExecutionFPGANative
	service.activeGameID = "dev-game"
	service.plays["dev"] = targetPlay{execution: ExecutionFPGANative, gameID: "dev-game"}
	service.executionMu.Unlock()
	inputAttached := map[string]bool{"dev": true, "kit2": true}
	var resetNames []string
	service.SetTargetReset(func(name string) {
		resetNames = append(resetNames, name)
		inputAttached[name] = false
	})
	if _, err := service.StatusTarget(context.Background(), "kit2"); err != nil {
		t.Fatalf("initial kit2 status: %v", err)
	}
	service.executionMu.Lock()
	service.plays["kit2"] = targetPlay{execution: ExecutionFPGANative, gameID: "kit2-game"}
	service.executionMu.Unlock()
	boot.Store("boot-after")
	if _, err := service.StatusTarget(context.Background(), "kit2"); err != nil {
		t.Fatalf("reconciled kit2 status: %v", err)
	}
	if len(resetNames) != 1 || resetNames[0] != "kit2" {
		t.Fatalf("input reset targets = %v, want [kit2]", resetNames)
	}
	if inputAttached["kit2"] || !inputAttached["dev"] {
		t.Fatalf("input attachments after kit2 reboot = %v", inputAttached)
	}
	service.executionMu.Lock()
	defer service.executionMu.Unlock()
	if service.activeTarget != "dev" || service.activeGameID != "dev-game" {
		t.Fatalf("foreground session changed: target=%q game=%q", service.activeTarget, service.activeGameID)
	}
	if _, ok := service.plays["kit2"]; ok {
		t.Fatal("rebooted kit2 play survived")
	}
}

func TestReconnectValidatesIdentityAndNeverMutates(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	for _, tc := range []struct {
		name, id  string
		duplicate bool
		want      bool
	}{{"matching", id, false, true}, {"wrong", "b54f2c65-cf14-4643-a042-d09825463d44", false, false}, {"duplicate", id, true, false}, {"authentication", id, false, false}} {
		t.Run(tc.name, func(t *testing.T) {
			mutations := 0
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" {
					mutations++
				}
				if r.Header.Get("Authorization") != "Bearer secret" || tc.name == "authentication" {
					w.WriteHeader(401)
					return
				}
				switch r.URL.Path {
				case "/v1/health":
					json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: tc.id, BootID: "new", Ready: true})
				case "/v1/kit/lease":
					json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
				case "/v1/status":
					json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
				}
			}))
			defer srv.Close()
			base, _ := url.Parse("http://127.0.0.1:1")
			client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(targetclient.NewKitLease(base, "secret", srv.Client(), "host", "test"))
			s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, Address: base.String(), Agent: "secret", TargetID: id}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
			s.resolveTarget = func(context.Context, string) ([]string, error) {
				if tc.duplicate {
					return []string{srv.URL, "http://127.0.0.1:2"}, nil
				}
				return []string{srv.URL}, nil
			}
			_, err := s.Health(context.Background())
			if (err == nil) != tc.want {
				t.Fatalf("health err %v want success %v", err, tc.want)
			}
			if tc.want && s.TargetConnection().State != "ready" {
				t.Fatalf("%+v", s.TargetConnection())
			}
			if mutations != 0 {
				t.Fatalf("mutations %d", mutations)
			}
		})
	}
}

func TestDiscoveryHealthRecheck(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	const address = "http://kit.test"
	for _, tc := range []struct {
		name, state           string
		health, lease, status int
	}{
		{"recovered", "ready", 2, 1, 1},
		{"empty browse", "ready", 2, 1, 1},
		{"foreign lease", "busy", 2, 1, 1},
		{"missing generation", "disconnected", 2, 1, 0},
		{"wrong identity", "disconnected", 2, 0, 0},
		{"wrong version", "version_mismatch", 2, 0, 0},
		{"still offline", "disconnected", 2, 0, 0},
		{"initial rejection", "disconnected", 1, 0, 0},
		{"initial mismatch", "disconnected", 1, 0, 0},
		{"ambiguous", "disconnected", 1, 0, 0},
		{"browse error", "disconnected", 1, 0, 0},
		{"canceled", "disconnected", 1, 0, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				var health, lease, status, browses int
				transport := discoveredStopTransport(func(r *http.Request) (*http.Response, error) {
					if r.Method != http.MethodGet || r.URL.Host != "kit.test" || r.Header.Get("Authorization") != "Bearer secret" {
						t.Fatalf("unexpected request %s %s", r.Method, r.URL)
					}
					w := httptest.NewRecorder()
					enc := json.NewEncoder(w)
					switch r.URL.Path {
					case "/v1/health":
						health++
						h := protocol.Health{Ready: true, APIVersion: "v1", TargetID: id, BootID: "same"}
						switch {
						case tc.name == "initial rejection":
							w.WriteHeader(http.StatusUnauthorized)
						case tc.name == "initial mismatch":
							h.TargetID = "another-kit"
						case health == 1 || tc.name == "still offline":
							<-r.Context().Done()
							return nil, r.Context().Err()
						case tc.name == "wrong identity":
							h.TargetID = "another-kit"
						case tc.name == "wrong version":
							h.APIVersion = "v2"
						}
						enc.Encode(h)
					case "/v1/kit/lease":
						lease++
						o := targetclient.KitOwnership{State: "free"}
						if tc.name == "foreign lease" {
							o.State, o.Generation = "held", "other"
						} else if tc.name == "missing generation" {
							o.State = "held"
						}
						enc.Encode(o)
					case "/v1/status":
						status++
						enc.Encode(protocol.Status{State: protocol.StateIdle})
					default:
						t.Fatalf("unexpected path %s", r.URL.Path)
					}
					return w.Result(), nil
				})
				base, _ := url.Parse(address)
				client := targetclient.NewClient(base, "secret", &http.Client{Transport: transport})
				target := TargetConfig{Name: "kit", Enabled: true, TargetID: id, Address: address, Agent: "secret"}
				s := newService(Config{Targets: []TargetConfig{target}, SelectedTarget: target.Name, RequestTimeout: 5 * time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				s.resolveTarget = func(browse context.Context, targetID string) ([]string, error) {
					browses++
					if targetID != id {
						t.Fatalf("unexpected target %q", targetID)
					}
					if tc.name == "browse error" {
						return nil, errors.New("unavailable")
					}
					if tc.name == "empty browse" {
						return nil, nil
					}
					<-browse.Done()
					if tc.name == "canceled" {
						cancel()
					}
					if tc.name == "ambiguous" {
						return []string{address, "http://other.test"}, browse.Err()
					}
					return nil, browse.Err()
				}
				start := time.Now()
				_, err := s.Health(ctx)
				got := s.TargetConnection()
				if (err == nil) != (tc.status == 1) || got.State != tc.state || got.LeaseOwned {
					t.Fatalf("connection %+v, error %v", got, err)
				}
				if health != tc.health || browses != 1 || lease != tc.lease || status != tc.status {
					t.Fatalf("health=%d browse=%d lease=%d status=%d", health, browses, lease, status)
				}
				if tc.name == "still offline" {
					if elapsed := time.Since(start); elapsed != 2500*time.Millisecond || !s.nextLookup.After(time.Now()) {
						t.Fatalf("elapsed=%v, next lookup in %v", elapsed, time.Until(s.nextLookup))
					}
				}
			})
		})
	}
}

func TestAgentRestartReconcilesLostLeaseAndConnectsReady(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "same-kernel-boot", Ready: true})
		case "/v1/kit/lease":
			json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "/v1/kit/claim":
			json.NewEncoder(w).Encode(kitlease.Grant{Token: "launch-token", Status: kitlease.Status{State: "held", Generation: "launch-generation", ExpiresInMS: 60000}})
		case "/v1/status":
			json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	lease := targetclient.NewKitLease(base, "secret", srv.Client(), "host", "test")
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(lease)
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	// This is the pre-restart host state: its OS boot id is unchanged, but
	// the process restart lost the kit's old lease generation and play.
	s.connection = TargetConnection{State: "connecting", Address: srv.URL, TargetID: id, BootID: "same-kernel-boot", leaseSeen: true, leaseOwned: true, leaseGeneration: "old-generation"}
	s.plays["kit"] = targetPlay{execution: ExecutionFPGANative, gameID: "old-game", system: "fpga_native"}
	started := time.Now()
	if _, err := s.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(started); elapsed > time.Second {
		t.Fatalf("restart reconnect took %v", elapsed)
	}
	if got := s.TargetConnection().State; got != "ready" {
		t.Fatalf("connection state %q, want ready", got)
	}
	if plays := s.PlaySessions(); len(plays) != 0 {
		t.Fatalf("stale play sessions after idle restart: %+v", plays)
	}
	claimReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, nil)
	if err := lease.Authorize(claimReq, true); err != nil {
		t.Fatalf("immediate claim after ready: %v", err)
	}
}

func TestAgentRestartAfterIdleSnapshotDropsNewPlay(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "same-kernel-boot", Ready: true})
		case "/v1/kit/lease":
			_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "/v1/kit/claim":
			_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "launch-token", Status: kitlease.Status{State: "held", Generation: "launch-generation", ExpiresInMS: 60000}})
		case "/v1/status":
			_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	lease := targetclient.NewKitLease(base, "secret", srv.Client(), "host", "test")
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(lease)
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	if _, err := s.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if s.TargetConnection().leaseOwned {
		t.Fatal("initial idle snapshot unexpectedly owned a lease")
	}
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, nil)
	if err := lease.Authorize(req, true); err != nil {
		t.Fatal(err)
	}
	s.plays["kit"] = targetPlay{execution: ExecutionFPGANative, gameID: "old-game", system: "fpga_native"}
	// The agent restarts before the monitor takes another ownership snapshot.
	if _, err := s.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := s.TargetConnection().State; got != "ready" {
		t.Fatalf("connection state = %q", got)
	}
	if plays := s.PlaySessions(); len(plays) != 0 {
		t.Fatalf("stale play after agent restart: %+v", plays)
	}
	claimReq, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, nil)
	if err := lease.Authorize(claimReq, true); err != nil {
		t.Fatalf("immediate claim after ready: %v", err)
	}
}

func TestFreshHostConnectsToRestartedAgent(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "same-kernel-boot", Ready: true})
		case "/v1/kit/lease":
			json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "/v1/status":
			json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(targetclient.NewKitLease(base, "secret", srv.Client(), "host", "test"))
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	if _, err := s.Health(context.Background()); err != nil || s.TargetConnection().State != "ready" {
		t.Fatalf("fresh host health err=%v connection=%+v", err, s.TargetConnection())
	}
}

func TestReconnectCancellationBackoffAndDuplicateConcurrentLookup(t *testing.T) {
	base, _ := url.Parse("http://127.0.0.1:1")
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa", Address: base.String(), Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, targetclient.NewClient(base, "secret", nil))
	var calls atomic.Int32
	entered := make(chan struct{})
	s.resolveTarget = func(ctx context.Context, _ string) ([]string, error) {
		calls.Add(1)
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	finished := make(chan struct{})
	go func() { defer close(finished); _, _ = s.Health(context.Background()) }()
	<-entered
	s.cancelTargetLookup()
	select {
	case <-finished:
	case <-time.After(time.Second):
		t.Fatal("lookup did not cancel")
	}
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); _, _ = s.Health(context.Background()) }()
	}
	wg.Wait()
	if calls.Load() != 1 {
		t.Fatalf("backoff/concurrent lookup count %d", calls.Load())
	}
	s.connectionMu.Lock()
	if delay := time.Until(s.nextLookup); delay <= 0 || delay > time.Second {
		t.Fatalf("first backoff %v", delay)
	}
	s.connectionMu.Unlock()
	for i := 1; i < 7; i++ {
		s.connectionFailed(s.TargetConnection(), errors.New("unavailable"))
	}
	s.connectionMu.Lock()
	delay := time.Until(s.nextLookup)
	s.connectionMu.Unlock()
	if delay < 14*time.Second || delay > 15*time.Second {
		t.Fatalf("capped backoff %v", delay)
	}
}

func TestDevelopmentRecoveryResolvesChangedAddressWithoutReplayingMutation(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	var mutations atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			mutations.Add(1)
		}
		switch r.URL.Path {
		case "/v1/health":
			json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "new", Ready: true})
		case "/v1/kit/lease":
			json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "/v1/status":
			json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		}
	}))
	defer server.Close()
	old, _ := url.Parse("http://127.0.0.1:1")
	client := targetclient.NewClient(old, "secret", server.Client()).WithKitLease(targetclient.NewKitLease(old, "secret", server.Client(), "test", "test"))
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", TargetID: id, Address: old.String(), Agent: "secret", Enabled: true}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.resolveTarget = func(context.Context, string) ([]string, error) { return []string{server.URL}, nil }
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	status, err := waitForDevelopmentRecovery(ctx, client, "old", s.developmentRecoveryHealth(client, "old"))
	if err != nil || status.State != protocol.StateIdle || client.EndpointURL().String() != server.URL {
		t.Fatalf("status=%+v err=%v endpoint=%s", status, err, client.EndpointURL())
	}
	if mutations.Load() != 0 {
		t.Fatal("replayed mutation")
	}
}

func TestDisableCancelsLookupAndLeavesUnownedOfflineTargetDisabled(t *testing.T) {
	base, _ := url.Parse("http://127.0.0.1:1")
	target := TargetConfig{Name: "kit", Enabled: true, Address: base.String(), Agent: "secret", TargetID: "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"}
	s := newService(Config{Targets: []TargetConfig{target}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, targetclient.NewClient(base, "secret", nil))
	entered := make(chan struct{})
	done := make(chan struct{})
	s.resolveTarget = func(ctx context.Context, _ string) ([]string, error) {
		close(entered)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	go func() { defer close(done); _, _ = s.Health(context.Background()) }()
	<-entered
	target.Enabled = false
	targets := []TargetConfig{target}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := s.PatchLibrarySettings(ctx, LibraryConfigPatch{Targets: &targets}); err != nil {
		t.Fatal(err)
	}
	<-done
	if s.LibrarySettings().Targets[0].Enabled {
		t.Fatal("disable did not publish")
	}
}

func TestSameBootAddressChangeInvalidatesLocalInputHandle(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	var mutations atomic.Int32
	peer := func() *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" {
				mutations.Add(1)
			}
			switch r.URL.Path {
			case "/v1/health":
				json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "same", Ready: true})
			case "/v1/kit/lease":
				json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
			case "/v1/status":
				json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
			}
		}))
	}
	old := peer()
	next := peer()
	defer next.Close()
	base, _ := url.Parse(old.URL)
	client := targetclient.NewClient(base, "secret", old.Client()).WithKitLease(targetclient.NewKitLease(base, "secret", old.Client(), "host", "test"))
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", TargetID: id, Enabled: true, Address: old.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	if _, err := s.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	conn, remote := net.Pipe()
	defer remote.Close()
	defer conn.Close()
	s.SetTargetReset(func(string) { conn.Close() })
	old.Close()
	s.resolveTarget = func(context.Context, string) ([]string, error) { return []string{next.URL}, nil }
	if _, err := s.Status(context.Background()); err != nil {
		t.Fatal(err)
	}
	remote.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := remote.Read(make([]byte, 1)); err != io.EOF {
		t.Fatalf("old input transport remains open: %v", err)
	}
	if client.EndpointURL().String() != next.URL || mutations.Load() != 0 {
		t.Fatal("wrong endpoint or unexpected mutation")
	}
}

func TestNamedSiblingStopDiscoversChangedAddress(t *testing.T) {
	const kit2ID = "3aa1b84f-17b5-41f7-9fc7-f91bc4e8814a"
	const generation = "kit2-generation"
	var oldStops, newStops atomic.Int32
	peer := func(stops *atomic.Int32) *httptest.Server {
		return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			switch r.URL.Path {
			case "/v1/health":
				_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: kit2ID, BootID: "same-boot", Ready: true})
			case "/v1/kit/claim":
				_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "kit2-token", Status: kitlease.Status{State: "held", Generation: generation, ExpiresInMS: 60000}})
			case "/v1/kit/lease":
				_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "held", Generation: generation, Owner: "fogcast@test"})
			case "/v1/status":
				_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateActive})
			case "/v1/stop":
				if r.Header.Get(targetclient.KitLeaseHeader) != "kit2-token" {
					t.Errorf("Stop lease header = %q", r.Header.Get(targetclient.KitLeaseHeader))
				}
				stops.Add(1)
				_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
			default:
				http.NotFound(w, r)
			}
		}))
	}
	old := peer(&oldStops)
	next := peer(&newStops)
	defer next.Close()
	oldBase, _ := url.Parse(old.URL)
	lease := targetclient.NewKitLease(oldBase, "kit2-secret", old.Client(), "host", "test")
	kit2 := targetclient.NewClient(oldBase, "kit2-secret", old.Client()).WithKitLease(lease)
	claimRequest, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, old.URL, nil)
	if err := lease.Authorize(claimRequest, true); err != nil {
		t.Fatalf("claim kit2 lease: %v", err)
	}
	dev := &fakeServiceClient{statusResult: protocol.Status{State: protocol.StateActive}}
	service := newService(Config{
		Targets: []TargetConfig{
			{Name: "dev", TargetID: "4a6fb044-1fca-40ef-93ee-e6a9bb4ce56b", Enabled: true, Address: "http://dev.invalid"},
			{Name: "kit2", TargetID: kit2ID, Enabled: true, Address: old.URL, Agent: "kit2-secret"},
		},
		SelectedTarget: "dev", RequestTimeout: time.Second,
	}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, dev,
		withTargetClientFactory(func(target TargetConfig) (serviceClient, error) {
			if target.Name == "kit2" {
				return kit2, nil
			}
			return nil, errors.New("unexpected target factory request")
		}),
	)
	service.executionMu.Lock()
	service.activeTarget = "dev"
	service.activeExecution = ExecutionFPGANative
	service.activeGameID = "dev-game"
	service.plays["dev"] = targetPlay{execution: ExecutionFPGANative, gameID: "dev-game"}
	service.executionMu.Unlock()
	if _, err := service.StatusTarget(context.Background(), "kit2"); err != nil {
		t.Fatalf("initial kit2 status: %v", err)
	}
	service.executionMu.Lock()
	service.plays["kit2"] = targetPlay{execution: ExecutionFPGANative, gameID: "kit2-game"}
	service.executionMu.Unlock()
	old.Close()
	service.resolveTarget = func(_ context.Context, targetID string) ([]string, error) {
		if targetID != kit2ID {
			t.Fatalf("discovery target ID = %q", targetID)
		}
		return []string{next.URL}, nil
	}
	if _, err := service.StopTarget(context.Background(), "kit2"); err != nil {
		t.Fatalf("StopTarget after address change: %v", err)
	}
	if kit2.EndpointURL().String() != next.URL || oldStops.Load() != 0 || newStops.Load() != 1 {
		t.Fatalf("endpoint=%s old stops=%d new stops=%d", kit2.EndpointURL(), oldStops.Load(), newStops.Load())
	}
	service.executionMu.Lock()
	defer service.executionMu.Unlock()
	if _, ok := service.plays["dev"]; !ok {
		t.Fatal("sibling Stop discarded foreground dev play")
	}
	if _, ok := service.plays["kit2"]; ok {
		t.Fatal("stopped kit2 play survived")
	}
}

func TestProtocolMismatchIsVisibleAndDoesNotLaunch(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	var launches int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/health":
			json.NewEncoder(w).Encode(protocol.Health{
				APIVersion: "v2", Ready: true, TargetID: id, BootID: "boot",
				Artifacts: &protocol.Artifacts{RuntimeCommit: strings.Repeat("b", 40)},
			})
		case "/v1/kit/lease":
			json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "/v1/status":
			json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		case "/v1/launch":
			launches++
			json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateActive})
		default:
			t.Fatalf("unexpected %s", r.URL.Path)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, Address: srv.URL, Agent: "secret", TargetID: id}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{games: []catalog.Game{{ID: "megadrive-sonic-the-hedgehog-2-world-rev-a-a6e9fedc03e1", System: protocol.SystemMegaDrive}}}, &fakeServiceScanner{}, &fakeServicePreparer{}, targetclient.NewClient(base, "secret", srv.Client()))
	if _, err := s.Health(context.Background()); err == nil {
		t.Fatal("unsupported protocol admitted")
	}
	if got := s.TargetConnection(); got.State != "version_mismatch" || got.Message == "" {
		t.Fatalf("%+v", got)
	}
	if _, err := s.Health(context.Background()); err == nil {
		t.Fatal("launch succeeded")
	} else if apiErr, ok := err.(*protocol.APIError); !ok || apiErr.Code != protocol.CodeVersionMismatch {
		t.Fatalf("err=%v", err)
	}
	if launches != 0 {
		t.Fatalf("target launch calls %d", launches)
	}
}

func TestLegacyPeerReportsReadinessAndActivityWithoutLeaseExtension(t *testing.T) {
	for _, tc := range []struct {
		name   string
		status protocol.Status
		want   string
	}{{"not ready", protocol.Status{State: protocol.StateIdle}, "connecting"}, {"active", protocol.Status{State: protocol.StateActive}, "active"}, {"recovery", protocol.Status{State: protocol.StateStopping, Recovery: protocol.RecoveryRebootRequired}, "recovery-required"}} {
		t.Run(tc.name, func(t *testing.T) {
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				switch r.URL.Path {
				case "/v1/health":
					json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", Ready: false})
				case "/v1/status":
					json.NewEncoder(w).Encode(tc.status)
				case "/v1/kit/lease":
					http.NotFound(w, r)
				default:
					t.Fatalf("unexpected operation %s", r.URL.Path)
				}
			}))
			defer srv.Close()
			base, _ := url.Parse(srv.URL)
			s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, targetclient.NewClient(base, "secret", srv.Client()))
			if _, err := s.Health(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got := s.TargetConnection().State; got != tc.want {
				t.Fatalf("state=%s want=%s", got, tc.want)
			}
		})
	}
}

func TestOwnedHeldLeaseAfterIdleStaysReady(t *testing.T) {
	health := protocol.Health{APIVersion: "v1", Ready: true}
	idle := protocol.Status{State: protocol.StateIdle}
	owned := connectionFromStatus(health, idle, targetclient.KitOwnership{
		State: "held", Owner: "fogcast@sofa", Owned: true,
	}, "http://kit", "kit-id")
	if owned.State != "ready" || owned.Message != "" || owned.Owner != "" {
		t.Fatalf("same shell after soft-stop = %+v", owned)
	}
	foreign := connectionFromStatus(health, idle, targetclient.KitOwnership{
		State: "held", Owner: "other-shell", Owned: false,
	}, "http://kit", "kit-id")
	if foreign.State != "busy" || foreign.Owner != "other-shell" || foreign.Message != "The kit is held by another session." {
		t.Fatalf("foreign holder = %+v", foreign)
	}
}

func TestHealthRefreshAcceptsMaintenanceWithoutOwnership(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	for _, tc := range []struct {
		state, want, owner, message string
	}{
		{"maintenance", "busy", "kit-maintainer", "The kit is reserved for software maintenance."},
		{"recovery-required", "recovery-required", "", "Target cleanup or recovery needs attention."},
	} {
		t.Run(tc.state, func(t *testing.T) {
			var mutations atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet {
					mutations.Add(1)
				}
				switch r.URL.Path {
				case "/v1/health":
					_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "same-kernel-boot", Ready: true})
				case "/v1/kit/lease":
					_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: tc.state, Generation: "maint-gen", Owner: "kit-maintainer", Purpose: "replace runtime"})
				case "/v1/kit/claim":
					_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: "stale-token", Status: kitlease.Status{State: "held", Generation: "old-generation", ExpiresInMS: 60000}})
				case "/v1/status":
					_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
				default:
					http.NotFound(w, r)
				}
			}))
			defer srv.Close()
			base, _ := url.Parse(srv.URL)
			lease := targetclient.NewKitLease(base, "secret", srv.Client(), "host", "test")
			client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(lease)
			s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
			req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, srv.URL, nil)
			if err := lease.Authorize(req, true); err != nil {
				t.Fatal(err)
			}
			if !client.HasKitGrant() {
				t.Fatal("claim did not retain a grant")
			}
			mutations.Store(0)
			s.plays["kit"] = targetPlay{execution: ExecutionFPGANative, gameID: "old-game", system: "fpga_native"}
			if _, err := s.Health(context.Background()); err != nil {
				t.Fatal(err)
			}
			got := s.TargetConnection()
			if got.State != tc.want || got.Owner != tc.owner || got.Message != tc.message || got.leaseOwned || client.HasKitGrant() {
				t.Fatalf("connection=%+v owned=%v grant=%v", got, got.leaseOwned, client.HasKitGrant())
			}
			if plays := s.PlaySessions(); len(plays) != 0 {
				t.Fatalf("stale play survived maintenance: %+v", plays)
			}
			if mutations.Load() != 0 {
				t.Fatalf("health refresh performed %d mutations", mutations.Load())
			}
		})
	}
}

func TestMaintenanceOwnershipIsNeverReportedReady(t *testing.T) {
	for _, owned := range []bool{false, true} {
		for _, state := range []string{"maintenance", "recovery-required"} {
			connection := connectionFromStatus(protocol.Health{APIVersion: "v1", Ready: true},
				protocol.Status{State: protocol.StateIdle}, targetclient.KitOwnership{
					State: state, Owner: "kit-maintainer", Owned: owned,
				}, "http://kit", "kit-id")
			if state == "maintenance" {
				if connection.State != "busy" || connection.Owner != "kit-maintainer" ||
					connection.Message != "The kit is reserved for software maintenance." {
					t.Fatalf("maintenance owned=%t: %+v", owned, connection)
				}
			} else if connection.State != "recovery-required" {
				t.Fatalf("blocked maintenance owned=%t: %+v", owned, connection)
			}
		}
	}
}

func TestTargetInvalidationClearsPackageAssociationAndRejection(t *testing.T) {
	base, _ := url.Parse("http://127.0.0.1:8182")
	client := targetclient.NewClient(base, "test", nil)
	s := newTestService(&fakeServiceCatalog{}, &fakeServicePreparer{}, client)
	s.plays[s.selectedTarget] = targetPlay{execution: ExecutionFPGADevelopment, packageID: "package", packageGeneration: 7,
		packageRejection: &protocol.APIError{Code: protocol.CodeUnrecognizedCore, Phase: "identity"}}
	s.invalidateTargetSession(client)
	if _, retained := s.plays[s.selectedTarget]; retained {
		t.Fatal("obsolete target package state survived invalidation")
	}
}

func TestTargetInvalidationPreservesOtherForegroundSession(t *testing.T) {
	devURL, _ := url.Parse("http://127.0.0.1:8182")
	kit2URL, _ := url.Parse("http://127.0.0.1:8282")
	devClient := targetclient.NewClient(devURL, "dev", nil)
	kit2Client := targetclient.NewClient(kit2URL, "kit2", nil)
	service := newService(
		Config{
			Targets: []TargetConfig{
				{Name: "dev", Enabled: true, Address: devURL.String()},
				{Name: "kit2", Enabled: true, Address: kit2URL.String()},
			},
			SelectedTarget: "dev",
		},
		Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, devClient,
	)
	service.targetMu.Lock()
	service.targetClients["kit2"] = kit2Client
	service.targetMu.Unlock()
	service.executionMu.Lock()
	service.activeTarget = "dev"
	service.activeExecution = ExecutionFPGANative
	service.activeGameID = "dev-game"
	service.plays["dev"] = targetPlay{execution: ExecutionFPGANative, gameID: "dev-game"}
	service.plays["kit2"] = targetPlay{execution: ExecutionFPGANative, gameID: "kit2-game"}
	service.executionMu.Unlock()

	service.invalidateTargetSession(kit2Client)

	service.executionMu.Lock()
	defer service.executionMu.Unlock()
	if service.activeTarget != "dev" || service.activeExecution != ExecutionFPGANative || service.activeGameID != "dev-game" {
		t.Fatalf("sibling invalidation cleared foreground session: target=%q execution=%q game=%q",
			service.activeTarget, service.activeExecution, service.activeGameID)
	}
	if _, ok := service.plays["dev"]; !ok {
		t.Fatal("sibling invalidation discarded foreground play")
	}
	if _, ok := service.plays["kit2"]; ok {
		t.Fatal("invalidated target play survived")
	}
}

func TestKitHostRestartRecoversSessionThroughDiscoveryAndStop(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	const token = "local-grant"
	var stopped, released bool
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/health":
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "same", Ready: true})
		case "POST /v1/kit/local/resume":
			_ = json.NewEncoder(w).Encode(kitlease.Grant{Token: token, Status: kitlease.Status{State: "held", Generation: "local-generation", ExpiresInMS: 600000}})
		case "GET /v1/kit/lease":
			_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "held", Generation: "local-generation"})
		case "GET /v1/status":
			state := protocol.StateActive
			if stopped {
				state = protocol.StateIdle
			}
			_ = json.NewEncoder(w).Encode(protocol.Status{State: state})
		case "POST /v1/kit/release":
			if r.Header.Get(targetclient.KitLeaseHeader) != token {
				http.Error(w, "missing grant", http.StatusForbidden)
				return
			}
			released = true
			_ = json.NewEncoder(w).Encode(kitlease.Status{State: "free"})
		case "POST /v1/stop":
			if r.Header.Get(targetclient.KitLeaseHeader) != token {
				http.Error(w, "missing grant", http.StatusForbidden)
				return
			}
			stopped = true
			_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	lease := targetclient.NewLocalKitLease(base, "secret", srv.Client())
	defer lease.Close(context.Background())
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(lease)
	cfg := Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second, UploadTimeout: time.Second}
	s := newService(cfg, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.kitHost = true
	if _, err := s.Health(context.Background()); err != nil {
		t.Fatal(err)
	}
	if !lease.Held() || !s.connection.leaseOwned {
		t.Fatalf("discovery did not recover local grant: %+v", s.connection)
	}
	status, err := s.Status(context.Background())
	if err != nil || status.State != protocol.StateActive {
		t.Fatalf("status=%+v err=%v", status, err)
	}
	if _, err = s.Stop(context.Background()); err != nil || !stopped {
		t.Fatalf("stop=%v stopped=%v", err, stopped)
	}
	if err = s.ReleaseKitLease(context.Background()); err != nil || !released {
		t.Fatalf("release=%v released=%v", err, released)
	}
}

func TestKitHostStatusDoesNotReportIdleWhenAgentIsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "agent unavailable", http.StatusServiceUnavailable)
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(targetclient.NewLocalKitLease(base, "secret", srv.Client()))
	cfg := Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: time.Second}
	s := newService(cfg, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.kitHost = true
	if status, err := s.Status(context.Background()); err == nil {
		t.Fatalf("unreachable agent reported status %+v", status)
	}
}

func TestConcurrentHealthCallsCoalesceSingleTargetProbe(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	var healthCalls, leaseCalls, statusCalls atomic.Int32
	healthEntered := make(chan struct{}, 4)
	var releaseHealth chan struct{}
	var releaseMu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/health":
			healthCalls.Add(1)
			select {
			case healthEntered <- struct{}{}:
			default:
			}
			releaseMu.Lock()
			gate := releaseHealth
			releaseMu.Unlock()
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "boot-1", Ready: true})
		case "GET /v1/kit/lease":
			leaseCalls.Add(1)
			_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "GET /v1/status":
			statusCalls.Add(1)
			_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(targetclient.NewKitLease(base, "secret", srv.Client(), "host", "test"))
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: 2 * time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)

	const callers = 4
	releaseHealth = make(chan struct{})
	errs := make(chan error, callers)
	for i := 0; i < callers; i++ {
		go func() {
			_, err := s.Health(context.Background())
			errs <- err
		}()
	}
	<-healthEntered
	// Give sibling goroutines time to join the in-flight probe.
	time.Sleep(50 * time.Millisecond)
	releaseMu.Lock()
	close(releaseHealth)
	releaseMu.Unlock()
	for i := 0; i < callers; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("caller %d health error: %v", i, err)
		}
	}
	if healthCalls.Load() != 1 || leaseCalls.Load() != 1 || statusCalls.Load() != 1 {
		t.Fatalf("calls health=%d lease=%d status=%d, want 1 each", healthCalls.Load(), leaseCalls.Load(), statusCalls.Load())
	}

	// Case 2a: Canceling a follower must not cancel the leader's probe.
	healthCalls.Store(0)
	leaseCalls.Store(0)
	statusCalls.Store(0)
	releaseMu.Lock()
	releaseHealth = make(chan struct{})
	releaseMu.Unlock()
	ctxFollower, cancelFollower := context.WithCancel(context.Background())
	errLeader := make(chan error, 1)
	errFollower := make(chan error, 1)
	go func() { _, err := s.Health(context.Background()); errLeader <- err }()
	<-healthEntered
	go func() { _, err := s.Health(ctxFollower); errFollower <- err }()
	time.Sleep(50 * time.Millisecond)
	cancelFollower()
	if got := <-errFollower; !errors.Is(got, context.Canceled) {
		t.Fatalf("canceled follower error = %v, want context.Canceled", got)
	}
	releaseMu.Lock()
	close(releaseHealth)
	releaseMu.Unlock()
	if got := <-errLeader; got != nil {
		t.Fatalf("leader error after follower cancel = %v, want nil", got)
	}
	if healthCalls.Load() != 1 || leaseCalls.Load() != 1 || statusCalls.Load() != 1 {
		t.Fatalf("follower cancel calls health=%d lease=%d status=%d, want 1 each", healthCalls.Load(), leaseCalls.Load(), statusCalls.Load())
	}

	// Case 2b: If the leader cancels while a follower is joined, the follower
	// transparently retries and succeeds instead of inheriting cancellation.
	healthCalls.Store(0)
	leaseCalls.Store(0)
	statusCalls.Store(0)
	releaseMu.Lock()
	releaseHealth = make(chan struct{})
	releaseMu.Unlock()
	ctxLeader, cancelLeader := context.WithCancel(context.Background())
	go func() { _, err := s.Health(ctxLeader); errLeader <- err }()
	<-healthEntered
	go func() { _, err := s.Health(context.Background()); errFollower <- err }()
	time.Sleep(50 * time.Millisecond)
	cancelLeader()
	if got := <-errLeader; !errors.Is(got, context.Canceled) {
		t.Fatalf("canceled leader error = %v, want context.Canceled", got)
	}
	// Release the follower's retry probe.
	<-healthEntered
	releaseMu.Lock()
	close(releaseHealth)
	releaseMu.Unlock()
	if got := <-errFollower; got != nil {
		t.Fatalf("follower error after leader cancel = %v, want nil", got)
	}
	if healthCalls.Load() != 2 || leaseCalls.Load() != 1 || statusCalls.Load() != 1 {
		t.Fatalf("leader cancel calls health=%d lease=%d status=%d, want 2/1/1", healthCalls.Load(), leaseCalls.Load(), statusCalls.Load())
	}
}

func TestStatusTargetCoalescesConcurrentHealthAndAvoidsDuplicateStatus(t *testing.T) {
	const id = "f2bb8d43-3cf5-4407-9a11-dfb7cb0086aa"
	var healthCalls, statusCalls atomic.Int32
	healthEntered := make(chan struct{}, 2)
	var releaseHealth chan struct{}
	var releaseMu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.Path {
		case "GET /v1/health":
			healthCalls.Add(1)
			select {
			case healthEntered <- struct{}{}:
			default:
			}
			releaseMu.Lock()
			gate := releaseHealth
			releaseMu.Unlock()
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
			_ = json.NewEncoder(w).Encode(protocol.Health{APIVersion: "v1", TargetID: id, BootID: "boot-1", Ready: true})
		case "GET /v1/kit/lease":
			_ = json.NewEncoder(w).Encode(targetclient.KitOwnership{State: "free"})
		case "POST /v1/kit/local/resume":
			w.WriteHeader(http.StatusForbidden)
			_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"code": "KIT_LEASE_REQUIRED", "message": "none"}})
		case "GET /v1/status":
			statusCalls.Add(1)
			_ = json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateIdle})
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()
	base, _ := url.Parse(srv.URL)
	lease := targetclient.NewLocalKitLease(base, "secret", srv.Client())
	defer lease.Close(context.Background())
	client := targetclient.NewClient(base, "secret", srv.Client()).WithKitLease(lease)
	s := newService(Config{Targets: []TargetConfig{{Name: "kit", Enabled: true, TargetID: id, Address: srv.URL, Agent: "secret"}}, SelectedTarget: "kit", RequestTimeout: 2 * time.Second}, Paths{}, &fakeServiceCatalog{}, &fakeServiceScanner{}, &fakeServicePreparer{}, client)
	s.kitHost = true

	// Case 1: Status publishes its refresh so a concurrent Health joins it, and
	// Status reuses the observed /v1/status without a duplicate request.
	releaseHealth = make(chan struct{})
	statusErr := make(chan error, 1)
	healthErr := make(chan error, 1)
	go func() {
		st, err := s.Status(context.Background())
		if err == nil && st.State != protocol.StateIdle {
			err = fmt.Errorf("status state = %q, want idle", st.State)
		}
		statusErr <- err
	}()
	<-healthEntered
	go func() {
		_, err := s.Health(context.Background())
		healthErr <- err
	}()
	time.Sleep(50 * time.Millisecond)
	close(releaseHealth)
	if err := <-statusErr; err != nil {
		t.Fatalf("status error: %v", err)
	}
	if err := <-healthErr; err != nil {
		t.Fatalf("health error: %v", err)
	}
	if healthCalls.Load() != 1 || statusCalls.Load() != 1 {
		t.Fatalf("calls health=%d status=%d, want 1 each", healthCalls.Load(), statusCalls.Load())
	}

	// Case 2: If Status caller cancels while a Health waiter has joined, Health
	// retries cleanly instead of inheriting Status's cancellation.
	healthCalls.Store(0)
	statusCalls.Store(0)
	releaseMu.Lock()
	releaseHealth = make(chan struct{})
	releaseMu.Unlock()
	statusCtx, cancelStatus := context.WithCancel(context.Background())
	go func() {
		_, err := s.Status(statusCtx)
		statusErr <- err
	}()
	<-healthEntered
	go func() {
		_, err := s.Health(context.Background())
		healthErr <- err
	}()
	time.Sleep(50 * time.Millisecond)
	cancelStatus()
	if err := <-statusErr; err == nil {
		t.Fatal("canceled status unexpectedly succeeded")
	}
	// Release the retry probe.
	<-healthEntered
	releaseMu.Lock()
	close(releaseHealth)
	releaseMu.Unlock()
	if err := <-healthErr; err != nil {
		t.Fatalf("joined health after status cancel failed: %v", err)
	}
}
