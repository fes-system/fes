package targetclient_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func TestDevelopmentMediaClientRequiresExistingLeaseAndSendsBinding(t *testing.T) {
	calls, claims := 0, 0
	wantPath, payload := "/v1/development/media", "raw"
	redirect := false
	status := protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{PackageID: strings.Repeat("a", 64), Generation: 9, BuildID: strings.Repeat("b", 32), ABI: protocol.RuntimeContract{ID: "fes.simple-computer", Major: 1}, ActiveInterfaces: []protocol.RuntimeInterface{{ID: "fes.media.blob", Major: 1}}}}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/kit/claim" {
			claims++
			json.NewEncoder(w).Encode(kitlease.Grant{Token: "secret", Status: kitlease.Status{State: "held", Generation: "gen", Owner: "test", Purpose: "test", ExpiresInMS: 60000, ExpiresAt: time.Now().Add(time.Minute)}})
			return
		}
		if r.URL.Path == "/v1/kit/release" {
			json.NewEncoder(w).Encode(kitlease.Status{State: "available"})
			return
		}
		calls++
		data, _ := io.ReadAll(r.Body)
		if r.URL.Path != wantPath || r.Header.Get(targetclient.KitLeaseHeader) != "secret" || r.Header.Get("X-FogCast-Package-ID") != strings.Repeat("a", 64) || r.Header.Get("X-FogCast-Core-Generation") != "9" || string(data) != payload || r.ContentLength != int64(len(payload)) || len(r.TransferEncoding) != 0 {
			t.Errorf("invalid upload: %s headers=%v data=%q", r.URL.Path, r.Header, data)
		}
		if redirect {
			w.Header().Set("Location", "/redirected")
			w.WriteHeader(http.StatusTemporaryRedirect)
			return
		}
		json.NewEncoder(w).Encode(status)
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	lease := targetclient.NewKitLease(base, "bearer", server.Client(), "test", "test")
	defer lease.Close(context.Background())
	client := targetclient.NewClient(base, "bearer", server.Client()).WithKitLease(lease)
	b := protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 9}
	if _, err := client.LoadDevelopmentMedia(context.Background(), 3, strings.NewReader("raw"), b); err == nil || claims != 0 || calls != 0 {
		t.Fatal("media acquired a new lease or dispatched unowned")
	}
	request, _ := http.NewRequest("POST", server.URL+"/v1/development/core", nil)
	if err := lease.Authorize(request, true); err != nil {
		t.Fatal(err)
	}
	got, err := client.LoadDevelopmentMedia(context.Background(), 3, strings.NewReader("raw"), b)
	if err != nil || !b.Matches(got) || calls != 1 || claims != 1 {
		t.Fatalf("status=%+v calls=%d claims=%d error=%v", got, calls, claims, err)
	}
	wantPath, payload = "/v1/development/media-stream", strings.Repeat("x", 512<<10)
	b.Stream = true
	status.CorePackage.ActiveInterfaces = append(status.CorePackage.ActiveInterfaces, protocol.RuntimeInterface{ID: protocol.MediaStreamInterface().ID, Major: 1})
	status.CorePackage.ProgrammingProfile = "mister-megadrive-v1"
	status.CorePackage.MediaStream = &protocol.MediaStreamCapability{Interface: protocol.MediaStreamInterface(), MinBytes: 1, MaxBytes: 4 << 20, ChunkBytes: 512}
	got, err = client.LoadDevelopmentMedia(context.Background(), int64(len(payload)), strings.NewReader(payload), b)
	if err != nil || !b.Matches(got) || calls != 2 {
		t.Fatalf("stream calls=%d err=%v", calls, err)
	}
	if _, err = client.LoadDevelopmentMedia(context.Background(), protocol.MaxMediaStreamBytes+1, strings.NewReader(payload), b); err == nil || calls != 2 {
		t.Fatal("oversize dispatched")
	}
	redirect = true
	if _, err = client.LoadDevelopmentMedia(context.Background(), int64(len(payload)), strings.NewReader(payload), b); err == nil || calls != 3 {
		t.Fatalf("redirect replayed: calls=%d err=%v", calls, err)
	}
	// Coleco application media completion carries the negotiated ports gamepad
	// projection. The real hardware regression rejected this successful reply.
	redirect = false
	wantPath, payload = "/v1/development/media", "raw"
	b.Stream = false
	status.CorePackage.ABI = protocol.RuntimeContract{ID: "fes.application", Major: 1}
	status.CorePackage.Gamepad = true
	status.CorePackage.MediaStream = nil
	status.CorePackage.ActiveInterfaces = []protocol.RuntimeInterface{{ID: "fes.gamepad.ports", Major: 1}, {ID: "fes.keypad.ports", Major: 1}, {ID: "fes.media.blob", Major: 1}, {ID: "fes.video.fixed-720p60", Major: 1}}
	got, err = client.LoadDevelopmentMedia(context.Background(), 3, strings.NewReader(payload), b)
	if err != nil || !b.Matches(got) || !got.CorePackage.Gamepad || calls != 4 {
		t.Fatalf("ports media completion calls=%d error=%v status=%+v", calls, err, got)
	}
	wantPath, payload = "/v1/development/media-stream", strings.Repeat("x", 512<<10)
	b.Stream = true
	status.CorePackage.ActiveInterfaces = append(status.CorePackage.ActiveInterfaces, protocol.RuntimeInterface{ID: protocol.MediaStreamInterface().ID, Major: 1})
	status.CorePackage.MediaStream = &protocol.MediaStreamCapability{Interface: protocol.MediaStreamInterface(), MinBytes: 1, MaxBytes: 4 << 20, ChunkBytes: 512}
	sort.Slice(status.CorePackage.ActiveInterfaces, func(i, j int) bool {
		return status.CorePackage.ActiveInterfaces[i].ID < status.CorePackage.ActiveInterfaces[j].ID
	})
	got, err = client.LoadDevelopmentMedia(context.Background(), int64(len(payload)), strings.NewReader(payload), b)
	if err != nil || !b.AcceptsSize(got, int64(len(payload))) || !got.CorePackage.Gamepad || calls != 5 {
		t.Fatalf("ports stream completion calls=%d error=%v status=%+v", calls, err, got)
	}
	redirect = true
	if _, err = client.LoadDevelopmentMedia(context.Background(), int64(len(payload)), strings.NewReader(payload), b); err == nil || calls != 6 {
		t.Fatalf("ports stream redirect replayed: calls=%d err=%v", calls, err)
	}
}

func TestStagedDiscGoesOnceAndLaunchesWithoutABody(t *testing.T) {
	sha, source := strings.Repeat("c", 64), strings.Repeat("e", 64)
	b := protocol.DevelopmentMediaBinding{PackageID: strings.Repeat("a", 64), Generation: 9, Stream: true, Staged: true, GameID: "psx-disc", BaseMediaID: sha}
	var requests []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/kit/claim" {
			json.NewEncoder(w).Encode(kitlease.Grant{Token: "secret", Status: kitlease.Status{State: "held", Generation: "gen", Owner: "test", Purpose: "test", ExpiresInMS: 60000, ExpiresAt: time.Now().Add(time.Minute)}})
			return
		}
		if r.URL.Path == "/v1/kit/release" {
			json.NewEncoder(w).Encode(kitlease.Status{State: "available"})
			return
		}
		body, _ := io.ReadAll(r.Body)
		requests = append(requests, strings.Join([]string{r.URL.Path, string(body), r.Header.Get(protocol.DiscSourceHeader), r.Header.Get(protocol.StagedMediaHeader)}, "|"))
		if strings.HasPrefix(r.URL.Path, "/v1/library/disc-images") {
			json.NewEncoder(w).Encode(protocol.DiskImageStatus{SHA256: sha, Size: 4, Staged: true})
			return
		}
		json.NewEncoder(w).Encode(protocol.Status{State: protocol.StateActive, Development: true, CorePackage: &protocol.CorePackageStatus{PackageID: b.PackageID, Generation: 9, BuildID: strings.Repeat("b", 32),
			ABI: protocol.RuntimeContract{ID: "fes.simple-computer", Major: 1}, ProgrammingProfile: "mister-megadrive-v1",
			ActiveInterfaces: []protocol.RuntimeInterface{{ID: "fes.media.blob", Major: 1}, {ID: protocol.MediaStreamInterface().ID, Major: 1}},
			MediaStream:      &protocol.MediaStreamCapability{Interface: protocol.MediaStreamInterface(), MinBytes: 1, MaxBytes: 4 << 20, ChunkBytes: 512}}})
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	lease := targetclient.NewKitLease(base, "bearer", server.Client(), "test", "test")
	defer lease.Close(context.Background())
	client := targetclient.NewClient(base, "bearer", server.Client()).WithKitLease(lease)
	if got, err := client.DiscImage(t.Context(), source); err != nil || !got.Staged || got.SHA256 != sha {
		t.Fatalf("probe %+v, %v", got, err)
	}
	if got, err := client.StageDiscImage(t.Context(), source, 4, strings.NewReader("disc")); err != nil || !got.Staged || got.SHA256 != sha {
		t.Fatalf("stage %+v, %v", got, err)
	}
	if _, err := client.LoadDevelopmentMedia(t.Context(), 4, http.NoBody, b); err != nil {
		t.Fatal(err)
	}
	want := []string{"/v1/library/disc-images/probe||" + source + "|", "/v1/library/disc-images|disc|" + source + "|", "/v1/development/media-stream|||4"}
	if strings.Join(requests, "\n") != strings.Join(want, "\n") {
		t.Fatalf("requests %q", requests)
	}
}
