package hostapi_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/appliance"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/internal/hostapi"
	"github.com/fes-system/fes/sources/software/protocol"
)

type kitImageService struct {
	*fakeService
	state     appliance.ImageState
	staged    []byte
	manifest  appliance.Manifest
	activated string
	confirmed bool
	stageErr  error
}

func (s *kitImageService) ApplianceImageState(context.Context) (appliance.ImageState, error) {
	return s.state, nil
}

func (s *kitImageService) StageApplianceImage(_ context.Context, m appliance.Manifest, r io.Reader) error {
	if s.stageErr != nil {
		return s.stageErr
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.staged, s.manifest = data, m
	return nil
}

func (s *kitImageService) ActivateApplianceImage(_ context.Context, image string) error {
	s.activated = image
	return nil
}

func (s *kitImageService) ConfirmApplianceImage(context.Context) (appliance.BootStatus, error) {
	s.confirmed = true
	return s.state.Status, nil
}

func TestKitImageRoutesCheckTheImageAgainstItsManifest(t *testing.T) {
	payload := bytes.Repeat([]byte("img"), 1000)
	sum := sha256.Sum256(payload)
	image := hex.EncodeToString(sum[:])
	rev := strings.Repeat("0", 40)
	manifest, err := json.Marshal(map[string]any{
		"format": 1, "board": "de10-nano", "boot_abi": "fes-bootstrap-v1", "version": "2026.12.15-1",
		"kernel_sha256": strings.Repeat("b", 64), "image_sha256": image, "image_size": len(payload),
		"fes_revision": rev, "fogcast_revision": rev, "runtime_revision": rev,
	})
	if err != nil {
		t.Fatal(err)
	}
	booted := strings.Repeat("f", 64)
	service := &kitImageService{fakeService: &fakeService{}, state: appliance.ImageState{Status: appliance.BootStatus{Board: "de10-nano", BootID: "b1", ImageSHA256: booted}}}
	server := httptest.NewServer(hostapi.New(service))
	defer server.Close()
	client := hostclient.NewClient(server.URL, server.Client())
	ctx := context.Background()

	if state, err := client.KitImageState(ctx); err != nil || state.Status.ImageSHA256 != booted {
		t.Fatalf("state = %+v, %v", state, err)
	}
	// A body that is not the image its manifest names never reaches the kit.
	if _, err := client.StageKitImage(ctx, manifest, int64(len(payload)-1), bytes.NewReader(payload[1:])); err == nil || service.staged != nil {
		t.Fatalf("short image staged: %v", err)
	}
	if _, err := client.StageKitImage(ctx, manifest, int64(len(payload)), bytes.NewReader(payload)); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(service.staged, payload) || service.manifest.ImageSHA256 != image {
		t.Fatal("staged image or manifest did not reach the kit")
	}
	// The kit's own space check reaches the caller with its sizes.
	service.stageErr = &protocol.APIError{Code: protocol.CodeUpdateNoSpace, StatusCode: http.StatusInsufficientStorage,
		Message: "insufficient release storage: need 219152384 bytes, available 147849216 bytes"}
	if _, err := client.StageKitImage(ctx, manifest, int64(len(payload)), bytes.NewReader(payload)); err == nil ||
		!strings.Contains(err.Error(), "507") || !strings.Contains(err.Error(), "need 219152384 bytes") {
		t.Fatalf("no-space stage = %v", err)
	}
	service.stageErr = nil
	if err := client.ActivateKitImage(ctx, image); err != nil || service.activated != image {
		t.Fatalf("activate = %v, kit got %q", err, service.activated)
	}
	if _, err := client.ConfirmKitImage(ctx); err != nil || !service.confirmed {
		t.Fatalf("confirm = %v", err)
	}

	// Activation names a staged image by hash and comes from a JSON request.
	req, _ := http.NewRequest(http.MethodPost, server.URL+"/api/v1/kit/image/activate", strings.NewReader(`{"image_sha256":"x"}`))
	req.Header.Set("Content-Type", "application/json")
	resp, err := server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("activate with a bad hash: %d", resp.StatusCode)
	}
	req, _ = http.NewRequest(http.MethodPost, server.URL+"/api/v1/kit/image/activate", strings.NewReader(`{"image_sha256":"`+image+`"}`))
	req.Header.Set("Content-Type", "text/plain")
	resp, err = server.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Fatalf("activate as a simple browser request: %d", resp.StatusCode)
	}
}

func TestKitImageRoutesNeedAKitHost(t *testing.T) {
	if code := serve(t, hostapi.New(&fakeService{}), http.MethodGet, "/api/v1/kit/image").Code; code != http.StatusNotImplemented {
		t.Fatalf("status without a kit = %d", code)
	}
}
