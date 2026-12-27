package httpapi_test

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type machineController struct {
	dataController
	machine   *protocol.LibraryMachineBinding
	game      string
	staged    []byte
	stagedSHA string
}

func (c *machineController) LoadLibraryMachineCore(ctx context.Context, n int64, r io.Reader, id string, b protocol.LibraryMachineBinding) (protocol.Status, *protocol.APIError) {
	c.machine, c.id = &b, id
	return protocol.Status{State: protocol.StateActive}, nil
}
func (c *machineController) InspectGameCoreData(ctx context.Context, n int64, r io.Reader, id, game string) (protocol.CoreDataInspection, *protocol.APIError) {
	c.game, c.id = game, id
	return protocol.CoreDataInspection{}, nil
}
func (c *machineController) DiskImage(ctx context.Context, sha string) (protocol.DiskImageStatus, *protocol.APIError) {
	if sha == c.stagedSHA {
		return protocol.DiskImageStatus{SHA256: sha, Size: int64(len(c.staged)), Staged: true}, nil
	}
	return protocol.DiskImageStatus{SHA256: sha}, nil
}
func (c *machineController) StageDiskImage(ctx context.Context, sha string, n int64, r io.Reader) (protocol.DiskImageStatus, *protocol.APIError) {
	data, _ := io.ReadAll(r)
	c.staged, c.stagedSHA = data, sha
	return protocol.DiskImageStatus{SHA256: sha, Size: n, Staged: true}, nil
}

func TestMachineRoutesCarryGameDiskAndSettings(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	c := &machineController{}
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithDevelopment(c), httpapi.WithKitLease(manager))
	sha := strings.Repeat("c", 64)
	send := func(path, lease string, body io.Reader, size int64, headers map[string]string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, body)
		req.ContentLength = size
		req.Header.Set("Authorization", "Bearer bearer")
		if size > 0 {
			req.Header.Set("Content-Type", "application/octet-stream")
		}
		req.Header.Set(httpapi.KitLeaseHeader, lease)
		for k, v := range headers {
			req.Header.Set(k, v)
		}
		out := httptest.NewRecorder()
		handler.ServeHTTP(out, req)
		return out
	}
	pkg := map[string]string{"X-FogCast-Package-ID": strings.Repeat("a", 64)}
	with := func(extra map[string]string) map[string]string {
		h := map[string]string{}
		for k, v := range pkg {
			h[k] = v
		}
		for k, v := range extra {
			h[k] = v
		}
		return h
	}

	// The probe reads without a lease; the upload is a kit mutation.
	out := send("/v1/library/disk-images/probe", "", http.NoBody, 0, map[string]string{protocol.DiskImageHeader: sha})
	var status protocol.DiskImageStatus
	if out.Code != 200 || json.Unmarshal(out.Body.Bytes(), &status) != nil || status.Staged || status.SHA256 != sha {
		t.Fatalf("probe %d %s", out.Code, out.Body)
	}
	image := strings.Repeat("x", 1<<20)
	if out := send("/v1/library/disk-images", "", strings.NewReader(image), 1<<20, map[string]string{protocol.DiskImageHeader: sha}); out.Code != 403 {
		t.Fatalf("upload without lease %d", out.Code)
	}
	if out := send("/v1/library/disk-images", grant.Token, strings.NewReader(image[:1000]), 1000, map[string]string{protocol.DiskImageHeader: sha}); out.Code != 400 {
		t.Fatalf("short upload %d", out.Code)
	}
	if out := send("/v1/library/disk-images", grant.Token, strings.NewReader(image), 1<<20, map[string]string{protocol.DiskImageHeader: "nope"}); out.Code != 400 {
		t.Fatalf("bad digest header %d", out.Code)
	}
	if out := send("/v1/library/disk-images", grant.Token, strings.NewReader(image), 1<<20, map[string]string{protocol.DiskImageHeader: sha}); out.Code != 200 || len(c.staged) != 1<<20 {
		t.Fatalf("upload %d %s", out.Code, out.Body)
	}

	// An explicit DS upload accepts partial sectors only under lease.
	card := map[string]string{protocol.DiskImageHeader: sha, protocol.ImageRoleHeader: "nds"}
	if out := send("/v1/library/disk-images", "", strings.NewReader(image[:513]), 513, card); out.Code != 403 {
		t.Fatal("unleased card", out.Code)
	}
	if out := send("/v1/library/disk-images", grant.Token, strings.NewReader(image[:513]), 513, card); out.Code != 200 || len(c.staged) != 513 {
		t.Fatal("DS upload", out.Code)
	}
	launch := with(map[string]string{protocol.LibraryGameHeader: "touch-1", protocol.NDSCardHeader: sha + ":262144"})
	if out := send("/v1/library/core/load", grant.Token, strings.NewReader("package"), 7, launch); out.Code != 200 || c.machine == nil || c.machine.GameID != "touch-1" || c.machine.NDSCard == nil || c.machine.NDSCard.SHA256 != sha || c.machine.NDSCard.SaveBytes != 262144 {
		t.Fatal("DS load", out.Code, c.machine)
	}
	launch[protocol.NDSCardHeader] = "/media/untrusted.nds:512"
	if out := send("/v1/library/core/load", grant.Token, strings.NewReader("package"), 7, launch); out.Code != 400 {
		t.Fatal("DS path accepted", out.Code)
	}

	// The library load passes the game and disk binding through.
	out = send("/v1/library/core/load", grant.Token, strings.NewReader("package"), 7, with(map[string]string{
		protocol.LibraryGameHeader: "ultima-vi", protocol.DiskImageHeader: sha, protocol.DiskGeometryHeader: "130/16/63"}))
	if out.Code != 200 || c.machine == nil || c.machine.GameID != "ultima-vi" || c.machine.Disk == nil || c.machine.Disk.SHA256 != sha ||
		c.machine.Disk.Geometry != (protocol.DiskGeometry{Cylinders: 130, Heads: 16, SectorsPerTrack: 63}) {
		t.Fatalf("machine load %d %+v", out.Code, c.machine)
	}
	if out := send("/v1/library/core/load", grant.Token, strings.NewReader("package"), 7, with(map[string]string{protocol.DiskImageHeader: sha, protocol.DiskGeometryHeader: "130/16/63"})); out.Code != 400 {
		t.Fatalf("disk without game %d", out.Code)
	}

	// Inspect and settings key the record by game.
	if out := send("/v1/library/core/data/inspect", "", strings.NewReader("package"), 7, with(map[string]string{protocol.LibraryGameHeader: "ultima-vi"})); out.Code != 200 || c.game != "ultima-vi" {
		t.Fatalf("game inspect %d %q", out.Code, c.game)
	}
	settings := with(map[string]string{protocol.LibraryGameHeader: "ultima-vi", "X-FogCast-Expected-Revision": "absent", protocol.MachineSettingsHeader: "3,0,1,0,576,5,1"})
	if out := send("/v1/library/core/settings", grant.Token, strings.NewReader("package"), 7, settings); out.Code != 200 ||
		c.update.Machine == nil || c.update.GameID != "ultima-vi" || c.update.Machine.SBBase != 0x240 {
		t.Fatalf("machine settings %d %+v", out.Code, c.update)
	}
	for name, bad := range map[string]map[string]string{
		"irq-9":       with(map[string]string{protocol.LibraryGameHeader: "ultima-vi", "X-FogCast-Expected-Revision": "absent", protocol.MachineSettingsHeader: "3,0,1,0,576,9,1"}),
		"no-game":     with(map[string]string{"X-FogCast-Expected-Revision": "absent", protocol.MachineSettingsHeader: "3,0,1,0,576,5,1"}),
		"with-paddle": with(map[string]string{protocol.LibraryGameHeader: "ultima-vi", "X-FogCast-Expected-Revision": "absent", protocol.MachineSettingsHeader: "3,0,1,0,576,5,1", "X-FogCast-Paddle-Speed": "1"}),
	} {
		if out := send("/v1/library/core/settings", grant.Token, strings.NewReader("package"), 7, bad); out.Code != 400 {
			t.Errorf("%s settings %d", name, out.Code)
		}
	}
	pcxtHeaders := with(map[string]string{protocol.LibraryGameHeader: "beast-1984", "X-FogCast-Expected-Revision": "absent", protocol.PcxtMachineSettingsHeader: "2,1"})
	if out := send("/v1/library/core/settings", grant.Token, strings.NewReader("package"), 7, pcxtHeaders); out.Code != 200 ||
		c.update.PcxtMachine == nil || c.update.GameID != "beast-1984" || c.update.PcxtMachine.VideoCard != 2 || c.update.PcxtMachine.MonoTint != 1 {
		t.Fatalf("pcxt machine settings %d %+v", out.Code, c.update)
	}
	for name, bad := range map[string]map[string]string{
		"card-3":      with(map[string]string{protocol.LibraryGameHeader: "beast-1984", "X-FogCast-Expected-Revision": "absent", protocol.PcxtMachineSettingsHeader: "3,0"}),
		"no-game":     with(map[string]string{"X-FogCast-Expected-Revision": "absent", protocol.PcxtMachineSettingsHeader: "2,1"}),
		"with-pc386":  with(map[string]string{protocol.LibraryGameHeader: "beast-1984", "X-FogCast-Expected-Revision": "absent", protocol.PcxtMachineSettingsHeader: "2,1", protocol.MachineSettingsHeader: "3,0,1,0,576,5,1"}),
		"with-paddle": with(map[string]string{protocol.LibraryGameHeader: "beast-1984", "X-FogCast-Expected-Revision": "absent", protocol.PcxtMachineSettingsHeader: "2,1", "X-FogCast-Paddle-Speed": "1"}),
	} {
		if out := send("/v1/library/core/settings", grant.Token, strings.NewReader("package"), 7, bad); out.Code != 400 {
			t.Errorf("pcxt %s settings %d", name, out.Code)
		}
	}
}

type diskUploadDeadlineRecorder struct {
	*httptest.ResponseRecorder
	readDeadlines  []time.Time
	writeDeadlines []time.Time
}

func (r *diskUploadDeadlineRecorder) SetReadDeadline(t time.Time) error {
	r.readDeadlines = append(r.readDeadlines, t)
	return nil
}

func (r *diskUploadDeadlineRecorder) SetWriteDeadline(t time.Time) error {
	r.writeDeadlines = append(r.writeDeadlines, t)
	return nil
}

func TestDiskImageUploadExtendsAndClearsConnectionDeadlines(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	c := &machineController{}
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithDevelopment(c), httpapi.WithKitLease(manager))
	sha := strings.Repeat("b", 64)
	body := strings.Repeat("y", 1<<20)
	req := httptest.NewRequest(http.MethodPost, "/v1/library/disk-images", strings.NewReader(body))
	req.ContentLength = 1 << 20
	req.Header.Set("Authorization", "Bearer bearer")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(httpapi.KitLeaseHeader, grant.Token)
	req.Header.Set(protocol.DiskImageHeader, sha)
	rec := &diskUploadDeadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
	start := time.Now()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("upload %d %s", rec.Code, rec.Body)
	}
	if len(rec.readDeadlines) != 2 || rec.readDeadlines[0].Sub(start) < 5*time.Minute+50*time.Second || !rec.readDeadlines[1].IsZero() {
		t.Fatalf("read deadlines = %v, want >=6m then cleared", rec.readDeadlines)
	}
	if len(rec.writeDeadlines) != 2 || rec.writeDeadlines[0].Sub(start) < 5*time.Minute+50*time.Second || !rec.writeDeadlines[1].IsZero() {
		t.Fatalf("write deadlines = %v, want >=6m then cleared", rec.writeDeadlines)
	}
}
