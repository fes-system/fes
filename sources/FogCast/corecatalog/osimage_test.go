package corecatalog

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testRev = "0123456789abcdef0123456789abcdef01234567"

func linuxDescriptor(t *testing.T) OSImageDescriptor {
	t.Helper()
	image, kernel := strings.Repeat("a", 64), strings.Repeat("b", 64)
	manifest, err := json.Marshal(map[string]any{
		"format": 1, "board": "de25-nano", "boot_abi": "fes-bootstrap-v1", "version": "2026.12.15-1",
		"kernel_sha256": kernel, "image_sha256": image, "image_size": 134217728,
		"fes_revision": testRev, "fogcast_revision": testRev, "runtime_revision": testRev,
	})
	if err != nil {
		t.Fatal(err)
	}
	return OSImageDescriptor{
		Format: OSImageDescriptorFormat, FormatVersion: "1.0",
		Platform: "de25-nano.linux", Board: "de25-nano", OS: OSLinux,
		Version: "2026.12.15-1", FESRevision: testRev,
		Payload:  OSImagePayload{Kind: PayloadApplianceRootfs, URL: "blobs/sha256/aa/" + image + ".img", SHA256: image, Size: 134217728},
		Requires: OSImageRequires{BootstrapABI: "fes-bootstrap-v1", KernelSHA256: kernel},
		Linux: &LinuxImage{
			ReleaseManifest: manifest,
			SoftwareBase: SoftwareBase{
				Board: "de25-nano", Architecture: "aarch64", BaseContract: "de25-base-1",
				Interfaces: map[string]string{"kit-host": "1.0"}, Requires: map[string]string{"menu.fes.display": "1.0"},
			},
		},
	}
}

func tamagoDescriptor() OSImageDescriptor {
	fit := strings.Repeat("c", 64)
	return OSImageDescriptor{
		Format: OSImageDescriptorFormat, FormatVersion: "1.0",
		Platform: "de25-nano.tamago", Board: "de25-nano", OS: OSTamaGo,
		Version: "2026.12.15-1", FESRevision: testRev,
		Payload:  OSImagePayload{Kind: PayloadDualBootFIT, URL: "blobs/sha256/cc/" + fit + ".itb", SHA256: fit, Size: 9 << 20},
		Requires: OSImageRequires{DualBootABI: DualBootABIV1},
	}
}

func roundTrip(t *testing.T, d OSImageDescriptor) (OSImageDescriptor, error) {
	t.Helper()
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	return DecodeOSImageDescriptor(raw)
}

func TestOSImageDescriptorRoundTrip(t *testing.T) {
	for _, d := range []OSImageDescriptor{linuxDescriptor(t), tamagoDescriptor()} {
		got, err := roundTrip(t, d)
		if err != nil {
			t.Fatalf("%s: %v", d.Platform, err)
		}
		if got.Payload != d.Payload || got.Requires != d.Requires {
			t.Fatalf("%s: round trip changed payload or requires: %+v", d.Platform, got)
		}
	}
	m, err := linuxDescriptor(t).ReleaseManifest()
	if err != nil || m.ImageSHA256 != strings.Repeat("a", 64) {
		t.Fatalf("release manifest = %+v, %v", m, err)
	}
}

func TestOSImageDescriptorRefusesInconsistentRecords(t *testing.T) {
	cases := map[string]func(*OSImageDescriptor){
		"platform not board.os":    func(d *OSImageDescriptor) { d.Platform = "de25-nano" },
		"linux payload kind":       func(d *OSImageDescriptor) { d.Payload.Kind = PayloadDualBootFIT },
		"payload not the manifest": func(d *OSImageDescriptor) { d.Payload.SHA256 = strings.Repeat("d", 64) },
		"kernel not the manifest":  func(d *OSImageDescriptor) { d.Requires.KernelSHA256 = strings.Repeat("d", 64) },
		"version not the manifest": func(d *OSImageDescriptor) { d.Version = "other" },
		"linux with dualboot abi":  func(d *OSImageDescriptor) { d.Requires.DualBootABI = DualBootABIV1 },
		"software base board":      func(d *OSImageDescriptor) { d.Linux.SoftwareBase.Board = "de10-nano" },
		"missing linux record":     func(d *OSImageDescriptor) { d.Linux = nil },
		"uppercase revision":       func(d *OSImageDescriptor) { d.FESRevision = strings.ToUpper(testRev) },
		"http payload":             func(d *OSImageDescriptor) { d.Payload.URL = "http://example.org/x.img" },
	}
	for name, mutate := range cases {
		d := linuxDescriptor(t)
		mutate(&d)
		if _, err := roundTrip(t, d); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	tamago := map[string]func(*OSImageDescriptor){
		"oversized FIT":     func(d *OSImageDescriptor) { d.Payload.Size = MaxDualBootFITSize + 1 },
		"other selector":    func(d *OSImageDescriptor) { d.Requires.DualBootABI = "fes-dualboot-v2" },
		"kernel on tamago":  func(d *OSImageDescriptor) { d.Requires.KernelSHA256 = strings.Repeat("b", 64) },
		"linux on tamago":   func(d *OSImageDescriptor) { d.Linux = linuxDescriptor(t).Linux },
		"rootfs on tamago":  func(d *OSImageDescriptor) { d.Payload.Kind = PayloadApplianceRootfs },
		"unknown os":        func(d *OSImageDescriptor) { d.OS, d.Platform = "zephyr", "de25-nano.zephyr" },
		"dotted board name": func(d *OSImageDescriptor) { d.Board, d.Platform = "de25.nano", "de25.nano.tamago" },
	}
	for name, mutate := range tamago {
		d := tamagoDescriptor()
		mutate(&d)
		if _, err := roundTrip(t, d); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestOSImageDescriptorFormatVersions(t *testing.T) {
	raw, err := json.Marshal(tamagoDescriptor())
	if err != nil {
		t.Fatal(err)
	}
	withField := strings.Replace(string(raw), `"format":"fes.os-image",`, `"format":"fes.os-image","later_field":true,`, 1)
	if _, err := DecodeOSImageDescriptor([]byte(withField)); err == nil {
		t.Fatal("unknown field accepted at the known minor")
	}
	newerMinor := strings.Replace(withField, `"format_version":"1.0"`, `"format_version":"1.4"`, 1)
	if _, err := DecodeOSImageDescriptor([]byte(newerMinor)); err != nil {
		t.Fatalf("higher minor with an optional field refused: %v", err)
	}
	newerMajor := strings.Replace(string(raw), `"format_version":"1.0"`, `"format_version":"2.0"`, 1)
	if _, err := DecodeOSImageDescriptor([]byte(newerMajor)); !errors.Is(err, ErrOSImageFormat) {
		t.Fatalf("major 2 = %v, want ErrOSImageFormat", err)
	}
	for _, bad := range []string{"1", "01.0", "1.0.0", ""} {
		s := strings.Replace(string(raw), `"format_version":"1.0"`, `"format_version":"`+bad+`"`, 1)
		if _, err := DecodeOSImageDescriptor([]byte(s)); err == nil {
			t.Errorf("format_version %q accepted", bad)
		}
	}
}

func TestOSImageDescriptorMatchesEntry(t *testing.T) {
	d := tamagoDescriptor()
	entry := OSImageV2{Platform: d.Platform, Version: d.Version}
	if err := d.MatchesEntry(entry); err != nil {
		t.Fatal(err)
	}
	entry.Platform = "de25-nano.linux"
	if err := d.MatchesEntry(entry); err == nil {
		t.Fatal("descriptor for another platform matched")
	}
}

func TestFetchOSImageIntoMemory(t *testing.T) {
	fit := []byte(strings.Repeat("fit", 1000))
	sum := sha256.Sum256(fit)
	d := tamagoDescriptor()
	d.Payload.SHA256, d.Payload.Size, d.Payload.URL = hex.EncodeToString(sum[:]), int64(len(fit)), "blobs/fit.itb"
	raw, err := json.Marshal(d)
	if err != nil {
		t.Fatal(err)
	}
	dsum := sha256.Sum256(raw)
	entry := OSImageV2{ID: "de25-nano.tamago-1", Version: d.Version, Platform: d.Platform, PublishedAt: "2026-12-15T00:00:00Z",
		URL: "blobs/d.json", SHA256: hex.EncodeToString(dsum[:]), Size: int64(len(raw))}
	payload := fit
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/blobs/d.json":
			_, _ = w.Write(raw)
		case "/blobs/fit.itb":
			_, _ = w.Write(payload)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	client := &RemoteClient{HTTPClient: srv.Client()}
	src := Source{ID: "official", BaseURL: srv.URL, Official: true, Enabled: true}
	ctx := context.Background()
	got, err := client.FetchOSImageDescriptor(ctx, src, entry)
	if err != nil || got.Payload.SHA256 != d.Payload.SHA256 {
		t.Fatalf("descriptor = %+v, %v", got, err)
	}
	data, err := client.FetchOSImagePayload(ctx, src, got, MaxDualBootFITSize)
	if err != nil || string(data) != string(fit) {
		t.Fatalf("payload = %d bytes, %v", len(data), err)
	}
	if _, err := client.FetchOSImagePayload(ctx, src, got, 10); err == nil {
		t.Fatal("payload over the limit fetched")
	}
	payload = []byte(strings.Repeat("bad", 1000))
	if _, err := client.FetchOSImagePayload(ctx, src, got, MaxDualBootFITSize); err == nil {
		t.Fatal("tampered payload accepted")
	}
	entry.Version = "other"
	if _, err := client.FetchOSImageDescriptor(ctx, src, entry); err == nil {
		t.Fatal("descriptor for another entry accepted")
	}

	older := entry
	older.ID, older.PublishedAt = "de25-nano.tamago-0", "2026-12-01T00:00:00Z"
	other := entry
	other.Platform = "de10-nano.linux"
	list := OSImagesFor(IndexV2{OSImages: []OSImageV2{older, other, entry}}, d.Platform)
	if len(list) != 2 || list[0].ID != entry.ID {
		t.Fatalf("OSImagesFor = %+v", list)
	}
}

func TestOpenOSImagePayloadChecksAsTheLastByteArrives(t *testing.T) {
	dir := t.TempDir()
	image := []byte(strings.Repeat("rootfs", 4000))
	sum := sha256.Sum256(image)
	if err := os.MkdirAll(filepath.Join(dir, "blobs"), 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(data []byte) {
		if err := os.WriteFile(filepath.Join(dir, "blobs", "img"), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	d := OSImageDescriptor{Payload: OSImagePayload{URL: "blobs/img", SHA256: hex.EncodeToString(sum[:]), Size: int64(len(image))}}
	src := Source{ID: "official", BaseURL: dir, Official: true, Enabled: true}
	client := &RemoteClient{}
	// readExact reads only Size bytes, as an upload with a fixed
	// Content-Length does, so the digest must be checked by then.
	readExact := func() error {
		r, err := client.OpenOSImagePayload(context.Background(), src, d)
		if err != nil {
			return err
		}
		defer r.Close()
		_, err = io.ReadFull(r, make([]byte, d.Payload.Size))
		return err
	}
	write(image)
	if err := readExact(); err != nil {
		t.Fatalf("good image: %v", err)
	}
	bad := append([]byte(nil), image...)
	bad[len(bad)-1] ^= 1
	write(bad)
	if err := readExact(); err == nil || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("tampered image: %v", err)
	}
	write(image[:len(image)-1])
	if err := readExact(); err == nil {
		t.Fatal("short image accepted")
	}
	write(append(append([]byte(nil), image...), 'x'))
	r, err := client.OpenOSImagePayload(context.Background(), src, d)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	if _, err := io.ReadAll(r); err == nil || !strings.Contains(err.Error(), "longer") {
		t.Fatalf("long image: %v", err)
	}
}
