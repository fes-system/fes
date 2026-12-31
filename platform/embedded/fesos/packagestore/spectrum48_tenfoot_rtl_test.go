// SPDX-License-Identifier: GPL-3.0-or-later
package packagestore_test

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	g "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/internal/launchertest"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

type rtlIO struct {
	input  io.WriteCloser
	output *bufio.Reader
	writes int
}

func (r *rtlIO) call(format string, args ...any) ([]uint64, error) {
	if _, err := fmt.Fprintf(r.input, format+"\n", args...); err != nil {
		return nil, err
	}
	line, err := r.output.ReadString('\n')
	if err != nil {
		return nil, err
	}
	fields := strings.Fields(line)
	if len(fields) < 3 || fields[0] != "R" || fields[1] != "1" {
		return nil, fmt.Errorf("Avalon model: %q", line)
	}
	values := make([]uint64, len(fields)-2)
	for i, field := range fields[2:] {
		values[i], err = strconv.ParseUint(field, 16, 64)
		if err != nil {
			return nil, err
		}
	}
	return values, nil
}

func (r *rtlIO) Read32(offset uint32) (uint32, error) {
	v, err := r.call("read %x", offset)
	if err != nil {
		return 0, err
	}
	if len(v) != 1 {
		return 0, computer.ErrProtocol
	}
	return uint32(v[0]), nil
}

func (r *rtlIO) Write32(offset, word uint32) error {
	r.writes++
	_, err := r.call("write %x %x", offset, word)
	return err
}

type spectrumSource struct {
	identity computer.Identity
	archive  []byte
	linked   *corepackage.LinkedArchive
	image    []byte
}

func spectrum48Source(t *testing.T, firmware []byte) spectrumSource {
	t.Helper()
	root := "../../../../sources/FogCast/corepackage/testdata/core-bundle-v3"
	buildID := os.Getenv("FES_SPECTRUM48_BUILD_ID")
	if buildID == "" {
		buildID = "00112233445566778899aabbccddeeff"
	}
	dir := t.TempDir()
	for destination, source := range map[string]string{
		"manifest.toml": "manifests/valid-nano-upload-16384.toml",
		"core.rbf":      "payloads/fes-fixture.rbf",
		"rom-map.json":  "maps/valid-nano-upload-16384.json",
	} {
		data, err := os.ReadFile(filepath.Join(root, source))
		if err != nil {
			t.Fatal(err)
		}
		if destination == "manifest.toml" {
			data = []byte(strings.NewReplacer(
				"fes.pong", "fes.spectrum",
				"fes-gp-v1", "de25-native-spectrum48-v1",
				"fes.simple-game", "fes.computer",
				"0123456789abcdef0123456789abcdef", buildID,
			).Replace(string(data)) + `
[[interfaces]]
id = "fes.media.spectrum-tape"
major = 2
minor = 0
required = true
`)
		}
		if err := os.WriteFile(filepath.Join(dir, destination), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := corepackage.CanonicalArchive(dir)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	archive, err := corepackage.RetainArchive(ctx, int64(len(raw)), bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	info := archive.Inspection()
	d := info.Descriptor
	rawControls, err := os.ReadFile(os.Getenv("FES_SPECTRUM48_CONTROLS"))
	if err != nil {
		t.Fatal(err)
	}
	var controls struct {
		Format        int    `json:"format"`
		Scope         string `json:"scope"`
		Build         string `json:"build_id"`
		Payload       string `json:"payload_sha256"`
		FirmwareBytes int64  `json:"firmware_bytes"`
		Computer      struct {
			Offset       uint32 `json:"peripheral_offset"`
			Span         uint32 `json:"span"`
			FetchCount   uint32 `json:"fetch_count_offset"`
			FetchAddress uint32 `json:"fetch_address_offset"`
		} `json:"computer"`
		Display struct {
			Offset  uint32 `json:"peripheral_offset"`
			Span    uint32 `json:"span"`
			Stop    uint32 `json:"stop_command"`
			Status  uint32 `json:"status_offset"`
			Drained uint32 `json:"drained_mask"`
			Retired uint32 `json:"retired_mask"`
			Base    uint32 `json:"grant_base"`
			Bytes   uint32 `json:"grant_bytes"`
		} `json:"display_reader"`
	}
	if err := json.Unmarshal(rawControls, &controls); err != nil {
		t.Fatal(err)
	}
	if controls.Format != 1 || controls.Scope != "de25-native-spectrum48-controls-v1" ||
		controls.Build != d.Build.ID || controls.Payload != d.Payload.SHA256 ||
		controls.FirmwareBytes != d.ROM.SourceSize ||
		controls.Computer.Offset != g.FesDe25ComputerPeripheralOffset || controls.Computer.Span != g.FesDe25ComputerSpan ||
		controls.Computer.FetchCount != g.FesDe25ComputerFetchCountOffset || controls.Computer.FetchAddress != g.FesDe25ComputerFetchAddressOffset ||
		controls.Display.Offset != g.FesDe25ScanoutPeripheralOffset || controls.Display.Span != g.FesDe25ScanoutSpan ||
		controls.Display.Stop != g.FesDe25ScanoutCommandStop || controls.Display.Status != g.FesDe25ScanoutStatusOffset ||
		controls.Display.Drained != g.FesDe25ScanoutStatusDrained ||
		controls.Display.Retired != 0x80000000 || controls.Display.Base != 0x95000000 ||
		controls.Display.Bytes != g.FesDe25ScanoutAllocationBytes {
		t.Fatal("generated control maps differ from package or driver")
	}
	compat, err := runtimeadmission.NewNanoComputerCompatibility()
	if err != nil || compat.CheckArchive(archive, info.PackageID) == nil {
		t.Fatal("the prototype package must stay refused by normal native admission", err)
	}
	if !corepackage.FirmwareUpload(d) || d.ROM.SourceSize != 16384 {
		t.Fatal("fixture lost the format-3 firmware upload contract")
	}
	if _, err := archive.LinkROMs(ctx, []corepackage.ROMSource{{ID: d.ROM.ID, Role: "firmware", Data: firmware[:8192]}}); err == nil {
		t.Fatal("short ROM accepted")
	}
	linked, err := archive.LinkROMs(ctx, []corepackage.ROMSource{{ID: d.ROM.ID, Role: "firmware", Data: firmware}})
	if err != nil {
		t.Fatal(err)
	}
	receipt := linked.Receipt()
	if receipt.PackageID != info.PackageID || receipt.ROMLink == nil || !receipt.ROMLink.ValidFor(d) ||
		receipt.ROMLink.ProgrammedSHA256 != d.Payload.SHA256 {
		t.Fatal("retained ROM receipt differs from the descriptor")
	}
	reader, err := linked.Source(d.ROM.ID, "firmware")
	if err != nil {
		t.Fatal(err)
	}
	image, err := io.ReadAll(io.LimitReader(reader, d.ROM.SourceSize+1))
	sum := sha256.Sum256(image)
	if err != nil || int64(len(image)) != d.ROM.SourceSize || hex.EncodeToString(sum[:]) != receipt.ROMLink.SourceSHA256 {
		t.Fatal("retained ROM differs from the receipt", err)
	}
	var identity computer.Identity
	identity.Capabilities = g.FesComputerCapabilityVideoFixed720p60 |
		g.FesComputerCapabilityKeyboardHid | g.FesComputerCapabilityGamepadPorts |
		g.FesComputerCapabilityAudioPcmS16Stereo48k | g.FesComputerCapabilityMediaSpectrumTape |
		g.FesComputerCapabilityVideoSessionDisplay
	build, err := hex.DecodeString(d.Build.ID)
	if err != nil || len(build) != len(identity.Build) {
		t.Fatal("invalid build identity", err)
	}
	copy(identity.Build[:], build)
	return spectrumSource{identity: identity, archive: raw, linked: linked, image: image}
}

type spectrumMailbox struct {
	*rtlIO
	finish func() error
}

type spectrumDisplay struct {
	*rtlIO
	replyAfterStop bool
	stopped        bool
}

func (s *spectrumDisplay) Read32(offset uint32) (uint32, error) {
	reply, err := s.call("display-read %x", offset)
	if err != nil {
		return 0, err
	}
	if len(reply) != 1 {
		return 0, computer.ErrProtocol
	}
	return uint32(reply[0]), nil
}

func (s *spectrumDisplay) Write32(offset, word uint32) error {
	_, err := s.call("display-write %x %x", offset, word)
	if err != nil || offset != g.FesDe25ScanoutCommandOffset || word != g.FesDe25ScanoutCommandStop {
		return err
	}
	s.stopped = true
	if s.replyAfterStop {
		status, err := s.Read32(g.FesDe25ScanoutStatusOffset)
		if err != nil {
			return err
		}
		if status&g.FesDe25ScanoutStatusDrained != 0 {
			return errors.New("scanout reported drained with replies still withheld")
		}
		_, err = s.call("display-reply")
		return err
	}
	return nil
}

func startSpectrumMailbox(t *testing.T, executable string) *spectrumMailbox {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 35*time.Second)
	cmd := exec.CommandContext(ctx, executable, "--native-mailbox")
	input, err := cmd.StdinPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		cancel()
		t.Fatal(err)
	}
	cmd.Stderr = os.Stderr
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	finish := sync.OnceValue(func() error {
		defer cancel()
		_ = input.Close()
		return cmd.Wait()
	})
	t.Cleanup(func() {
		if err := finish(); err != nil {
			t.Error(err)
		}
	})
	return &spectrumMailbox{rtlIO: &rtlIO{input: input, output: bufio.NewReader(output)}, finish: finish}
}

func checkSpectrumTapePlayback(ctx context.Context, mailbox *spectrumMailbox) error {
	for i := 0; i < 200; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		if _, err := mailbox.call("advance %x", 100000); err != nil {
			return err
		}
		result, err := mailbox.call("tape-result")
		if err != nil || len(result) != 1 {
			return fmt.Errorf("read Spectrum tape result: %v, %v", result, err)
		}
		if result[0] == 0xa53c817e {
			return nil
		}
	}
	return errors.New("Spectrum diagnostic did not decode the cassette bytes into RAM")
}

// The test host models reconfiguration and keeps each RTL process private to
// one play. Tenfoot uses its normal HTTP client; all machine operations reach
// the real Go driver and Spectrum Avalon slaves. The SD filesystem and
// package store are real. SD ownership and TF-A programming are modeled.
type spectrumTestHost struct {
	mu            sync.Mutex
	mailboxes     []*spectrumMailbox
	identity      computer.Identity
	store         *packagestore.Store
	request       packagestore.Request
	computer      *computer.Computer
	active        map[string]any
	launches      int
	returns       int
	retired       bool
	dropResponses bool
}

func (h *spectrumTestHost) launch(ctx context.Context, flight string) error {
	if h.retired || h.computer != nil || h.launches == len(h.mailboxes) {
		return errors.New("Spectrum launch unavailable")
	}
	selection, err := h.store.Retain(ctx, h.request)
	if err != nil {
		return err
	}
	var tape []byte
	if raw := selection.Tape(); len(raw) != 0 {
		if selection.TapeFormat() != packagestore.SpectrumTapeFormat ||
			!protocol.DeclaresSpectrumTape(selection.Inspection().Descriptor) {
			return computer.ErrArgument
		}
		tape, err = protocol.ConvertSpectrumTape(raw, computer.MaxInitialSpectrumTapeBytes)
		if err != nil {
			return err
		}
	}
	h.retired = true
	handoff, err := h.store.Contain(selection)
	if err != nil {
		return err
	}
	retained, err := handoff.Selection()
	if err != nil {
		return err
	}
	linked := retained.Linked()
	rom := retained.Inspection().Descriptor.ROM
	if linked == nil || rom == nil || rom.SourceSize != 16<<10 {
		return computer.ErrArgument
	}
	reader, err := linked.Source(rom.ID, rom.Role)
	if err != nil {
		return err
	}
	firmware, err := io.ReadAll(io.LimitReader(reader, rom.SourceSize+1))
	if err != nil {
		return err
	}
	if int64(len(firmware)) != rom.SourceSize {
		return computer.ErrArgument
	}
	mailbox := h.mailboxes[h.launches]
	limits := computer.Limits{Timeout: 15 * time.Second, MaxPolls: 512, Now: time.Now, Yield: func() {}}
	c, err := computer.Open(ctx, mailbox, limits, h.identity)
	if err != nil {
		return err
	}
	if err := c.Hold(ctx); err != nil {
		return err
	}
	before, err := c.Activity(ctx)
	if err != nil {
		return err
	}
	if err := c.LoadInitialFirmware(ctx, firmware); err != nil {
		return fmt.Errorf("upload retained Spectrum ROM: %w", err)
	}
	held, err := c.Activity(ctx)
	if err != nil || held != before {
		return fmt.Errorf("fetch changed while uploading ROM: %v, %v", held, err)
	}
	if len(tape) != 0 {
		if err := c.Hold(ctx); err != nil {
			return fmt.Errorf("hold Spectrum for retained tape: %w", err)
		}
		if err := c.LoadInitialSpectrumTape(ctx, tape); err != nil {
			return fmt.Errorf("upload retained Spectrum tape: %w", err)
		}
		held, err = c.Activity(ctx)
		if err != nil || held != before {
			return fmt.Errorf("fetch changed while uploading tape: %v, %v", held, err)
		}
	}
	if err := c.Run(ctx); err != nil {
		return err
	}
	if _, err := mailbox.call("advance %x", 100000); err != nil {
		return err
	}
	running, err := c.Activity(ctx)
	if err != nil || running.Cycles <= held.Cycles || running.Address >= 16384 {
		return fmt.Errorf("Spectrum fetch proof failed: %v, %v", running, err)
	}
	if len(tape) != 0 {
		if err := checkSpectrumTapePlayback(ctx, mailbox); err != nil {
			return err
		}
	}
	beats, err := mailbox.call("display-prime")
	if err != nil || len(beats) != 1 || beats[0] == 0 {
		return fmt.Errorf("display reader did not issue a burst: %v, %v", beats, err)
	}
	h.launches++
	h.active = map[string]any{
		"state": "active", "execution": "fpga_native", "media": "active",
		"id": fmt.Sprintf("spectrum-proof-%d", h.launches), "game_id": "spectrum48",
		"target": "de25-nano", "target_id": "offboard", "flight_id": flight,
		"core_package": map[string]any{
			"core_id": "fes.spectrum", "generation": h.launches,
			"abi": map[string]any{"id": "fes.computer", "major": 1, "minor": 0},
		},
	}
	h.computer, h.retired = c, false
	return nil
}

func (h *spectrumTestHost) stop(ctx context.Context) error {
	if h.retired {
		return computer.ErrRetired
	}
	if h.computer == nil {
		return nil
	}
	mailbox := h.mailboxes[h.launches-1]
	display := &spectrumDisplay{rtlIO: mailbox.rtlIO, replyAfterStop: !h.dropResponses}
	if err := h.computer.StopWithDisplay(ctx, display); err != nil {
		h.retired = true
		h.active = nil
		return err
	}
	if !display.stopped {
		return errors.New("display STOP missing")
	}
	if _, err := mailbox.call("check-secure-display-stop 5"); err != nil {
		h.retired, h.active = true, nil
		return err
	}
	if err := h.store.Resume(); err != nil {
		h.retired = true
		h.active = nil
		return err
	}
	if err := mailbox.finish(); err != nil {
		h.retired, h.active = true, nil
		return fmt.Errorf("finish retired Spectrum simulation: %w", err)
	}
	h.computer, h.active = nil, nil
	h.returns++
	return nil
}

func (h *spectrumTestHost) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	h.mu.Lock()
	defer h.mu.Unlock()
	encode := json.NewEncoder(w)
	w.Header().Set("Content-Type", "application/json")
	game := hostclient.Game{ID: "spectrum48", Title: "ZX Spectrum 48K diagnostic",
		System: "native", State: "available", RootOnline: true, Launchable: true}
	var err error
	switch {
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/games":
		_ = encode.Encode(map[string]any{"games": []hostclient.Game{game}})
		return
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/games/window":
		_ = encode.Encode(map[string]any{"games": []hostclient.Game{game}, "total": 1})
		return
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/launch":
		var request struct {
			ID string `json:"game_id"`
		}
		if json.NewDecoder(r.Body).Decode(&request) != nil || request.ID != game.ID {
			err = computer.ErrArgument
		} else {
			err = h.launch(r.Context(), r.Header.Get("X-FogCast-Flight-Id"))
		}
	case r.Method == http.MethodPost && r.URL.Path == "/api/v1/session/stop":
		err = h.stop(r.Context())
	case r.Method == http.MethodGet && r.URL.Path == "/api/v1/session":
	default:
		http.NotFound(w, r)
		return
	}
	if err != nil {
		w.WriteHeader(http.StatusConflict)
		_ = encode.Encode(map[string]any{"error": map[string]string{"code": "SPECTRUM_PROOF_FAILED", "message": err.Error()}})
	} else if h.active != nil {
		_ = encode.Encode(h.active)
	} else if h.retired {
		_ = encode.Encode(map[string]string{"state": "failed"})
	} else {
		_ = encode.Encode(map[string]string{"state": "idle", "execution": "fpga_native"})
	}
}

func TestSpectrum48TenfootRTL(t *testing.T) {
	executable := os.Getenv("FES_SPECTRUM48_MAILBOX")
	if executable == "" {
		t.Skip("run the Spectrum sim.py with --native-mailbox")
	}
	image, err := os.ReadFile(os.Getenv("FES_SPECTRUM48_FIRMWARE"))
	if err != nil || len(image) != 16384 {
		t.Fatal("expected the 16 KiB open diagnostic ROM", err)
	}
	tape, err := os.ReadFile(os.Getenv("FES_SPECTRUM48_TAPE"))
	if err != nil || len(tape) == 0 {
		t.Fatal("expected the open Spectrum tape fixture", err)
	}
	source := spectrum48Source(t, image)
	t.Run("return failure", func(t *testing.T) {
		testSpectrum48Tenfoot(t, executable, source, nil, true)
	})
	t.Run("SD tape relaunch", func(t *testing.T) {
		testSpectrum48Tenfoot(t, executable, source, tape, false)
	})
}

func testSpectrum48Tenfoot(t *testing.T, executable string, source spectrumSource, tape []byte, failReturn bool) {
	t.Helper()
	store, lease, request := spectrumFATStore(t, source, tape)
	badRequest := request
	badRequest.Sources = append([]packagestore.Source(nil), request.Sources...)
	badRequest.Sources[0].Path = "BAD.ROM"
	if _, err := store.Retain(t.Context(), badRequest); err == nil || lease.stops != 0 {
		t.Fatal("wrong FAT ROM reached containment", err)
	}
	t.Run("display grants", func(t *testing.T) {
		for _, address := range []uint32{0x00100000, 0x95000020, 0x95800000} {
			mailbox := startSpectrumMailbox(t, executable)
			if issued, err := mailbox.call("check-display-grant %x", address); err != nil || len(issued) != 1 || issued[0] != 0 {
				t.Fatalf("scanout accepted foreign DMA grant %#x: %v, %v", address, issued, err)
			}
		}
		mailbox := startSpectrumMailbox(t, executable)
		if issued, err := mailbox.call("check-display-retirement"); err != nil || len(issued) != 1 || issued[0] != 0 {
			t.Fatalf("retired scanout became reusable: %v, %v", issued, err)
		}
	})
	host := &spectrumTestHost{identity: source.identity, store: store, request: request}
	server := httptest.NewServer(host)
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	app := tenfoot.NewApp(tenfoot.NewClient(server.URL, server.Client()), 640, 480)
	launchertest.Use(t, app)
	app.Start(ctx)
	defer app.Stop()
	wait := func(name string, ready func(tenfoot.Snapshot) bool) {
		t.Helper()
		for ctx.Err() == nil {
			app.Tick(time.Now())
			snapshot := app.Snapshot()
			if ready(snapshot) {
				return
			}
			time.Sleep(5 * time.Millisecond)
		}
		t.Fatalf("%s: session=%+v launch=%+v", name, app.Snapshot().Session, app.Snapshot().Launch)
	}
	wait("catalogue", func(s tenfoot.Snapshot) bool { return launchertest.Focus(s) == "spectrum48" })
	launches := 2
	if failReturn {
		launches++
	}
	for i := 1; i <= launches; i++ {
		mailbox := startSpectrumMailbox(t, executable)
		host.mu.Lock()
		host.mailboxes = append(host.mailboxes, mailbox)
		host.mu.Unlock()
		app.Press(tenfoot.CmdSelect, time.Now())
		wait("launch", func(s tenfoot.Snapshot) bool { return s.Session.State == "active" && s.GPUParked })
		injectFailure := failReturn && i == launches
		host.mu.Lock()
		host.dropResponses = injectFailure
		host.mu.Unlock()
		app.Press(tenfoot.CmdStop, time.Now())
		if !injectFailure {
			wait("return to library", func(s tenfoot.Snapshot) bool { return s.Session.State == "idle" && !s.GPUParked })
		}
	}
	if failReturn {
		wait("missing reader replies", func(_ tenfoot.Snapshot) bool {
			host.mu.Lock()
			defer host.mu.Unlock()
			return host.retired
		})
	}
	host.mu.Lock()
	defer host.mu.Unlock()
	if host.launches != launches || host.returns != 2 || host.retired != failReturn {
		t.Fatalf("launches=%d returns=%d retired=%t", host.launches, host.returns, host.retired)
	}
	if lease.stops != launches || lease.resumes != 2 || lease.receipt.Active == failReturn || lease.containedReads != 0 {
		t.Fatalf("unexpected storage lifecycle: stops=%d resumes=%d active=%t contained reads=%d",
			lease.stops, lease.resumes, lease.receipt.Active, lease.containedReads)
	}
	if failReturn {
		mailbox := host.mailboxes[launches-1]
		writes := mailbox.writes
		if !errors.Is(host.computer.Run(ctx), computer.ErrRetired) || mailbox.writes != writes {
			t.Fatal("uncertain drain allowed another GP mutation")
		}
	}
}

type spectrumFATLease struct {
	block.Device
	receipt                        sdcontrol.Receipt
	stops, resumes, containedReads int
}

func (d *spectrumFATLease) ReadSectors(lba uint64, dst []byte) error {
	if !d.receipt.Active {
		d.containedReads++
		return packagestore.ErrState
	}
	return d.Device.ReadSectors(lba, dst)
}

func (d *spectrumFATLease) LastReceipt() (sdcontrol.Receipt, bool) { return d.receipt, true }

func (d *spectrumFATLease) Quiesce() error {
	d.stops++
	d.receipt.Generation++
	d.receipt.Active, d.receipt.Prepared = false, false
	return nil
}

func (d *spectrumFATLease) Resume() error {
	d.resumes++
	d.receipt.Generation += 2
	d.receipt.Active, d.receipt.Prepared = true, true
	return nil
}

func spectrumFATStore(t *testing.T, source spectrumSource, tape []byte) (*packagestore.Store, *spectrumFATLease, packagestore.Request) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "native48.img")
	file, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := errors.Join(file.Truncate(64<<20), file.Close()); err != nil {
		t.Fatal(err)
	}
	if output, err := exec.Command("mformat", "-i", path, "-F", "::").CombinedOutput(); err != nil {
		t.Fatalf("mformat: %v: %s", err, output)
	}
	disk, err := block.OpenFile(path, true)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = disk.Close() })
	lease := &spectrumFATLease{Device: disk, receipt: sdcontrol.Receipt{Owner: 1, Generation: 1, Active: true, Prepared: true}}
	volume, err := fat.Mount(lease)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := bytes.Clone(source.image)
	corrupt[0] ^= 1
	const tapePath = "SPEC48.PZX"
	files := map[string][]byte{"SPEC48.FCP": source.archive, "SPEC48.ROM": source.image, "BAD.ROM": corrupt}
	var media packagestore.TapeRequest
	if len(tape) != 0 {
		files[tapePath] = tape
		media = packagestore.TapeRequest{Path: tapePath, Format: packagestore.SpectrumTapeFormat,
			Size: int64(len(tape)), SHA256: fmt.Sprintf("%x", sha256.Sum256(tape))}
	}
	for path, data := range files {
		if err := volume.CreateFile(t.Context(), path, data); err != nil {
			t.Fatal(err)
		}
	}
	if err := disk.Close(); err != nil {
		t.Fatal(err)
	}
	readOnly, err := block.OpenFile(path, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = readOnly.Close() })
	lease.Device = readOnly
	volume, err = fat.Mount(lease)
	if err != nil {
		t.Fatal(err)
	}
	store, err := packagestore.New(volume, lease)
	if err != nil {
		t.Fatal(err)
	}
	receipt := source.linked.Receipt()
	return store, lease, packagestore.Request{
		Path: "SPEC48.FCP", PackageID: receipt.PackageID, ReceiptSHA256: source.linked.ReceiptSHA256(),
		Tape: media,
		Sources: []packagestore.Source{{
			ID: receipt.ROMLink.ROMID, Role: "firmware", Path: "SPEC48.ROM", SHA256: receipt.ROMLink.SourceSHA256,
		}},
	}
}
