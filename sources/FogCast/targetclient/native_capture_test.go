package targetclient

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

func TestNativeCaptureRequiresAlreadyHeldLease(t *testing.T) {
	req := protocol.NativeCaptureRequest{Action: "status", CaptureID: strings.Repeat("a", 64), PackageID: strings.Repeat("6", 64), CoreGeneration: 7}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/session/recording" || r.Method != "POST" || r.Header.Get(KitLeaseHeader) != "held" || r.Header.Get("Authorization") != "Bearer secret" {
			t.Errorf("unexpected request %s", r.URL.Path)
		}
		var got protocol.NativeCaptureRequest
		if err := json.NewDecoder(r.Body).Decode(&got); err != nil || got != req {
			t.Error("incorrect capture request")
		}
		json.NewEncoder(w).Encode(protocol.NativeCaptureResult{CaptureID: req.CaptureID, CaptureState: "complete"})
	}))
	defer server.Close()
	base, _ := url.Parse(server.URL)
	client := NewClient(base, "secret", server.Client())
	if _, err := client.NativeCapture(context.Background(), req); !errors.Is(err, ErrKitLeaseLost) {
		t.Fatal("allowed a client without a lease", err)
	}
	lease := NewLocalKitLease(base, "secret", server.Client())
	client.WithKitLease(lease)
	if _, err := client.NativeCapture(context.Background(), req); !errors.Is(err, ErrKitLeaseLost) {
		t.Fatal("acquired a new lease", err)
	}
	lease.grant.Token = "held"
	lease.localExpiry = time.Now().Add(time.Minute)
	res, err := client.NativeCapture(context.Background(), req)
	if err != nil || res.CaptureState != "complete" {
		t.Fatal(res, err)
	}
}
