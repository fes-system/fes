// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"
)

type statFSMemFS struct {
	*memFS
	mount string
	label string
}

func (s *statFSMemFS) StatFS(context.Context) ([]StatFSInfo, error) {
	return []StatFSInfo{{
		Mount:      s.mount,
		FSType:     "fat32",
		Label:      s.label,
		TotalBytes: 64 << 20,
		FreeBytes:  32 << 20,
		UsedBytes:  32 << 20,
		Writable:   s.Writable(),
	}}, nil
}

func TestMountFSOverlayAndUSBEject(t *testing.T) {
	ctx := context.Background()
	rootMem := &statFSMemFS{memFS: newMemFS(true), mount: "/", label: "FES"}
	putMemFile(t, rootMem.memFS, "FES/PREFS.JSON", []byte(`{"theme":"retro"}`))

	usbMem := &statFSMemFS{memFS: newMemFS(true), mount: "/usb0", label: "USBSTICK"}
	var activeUSB FS
	ejected := false

	vfs := NewMountFS(rootMem, DynamicMount{
		Name:    "usb0",
		Resolve: func() FS { return activeUSB },
	})

	sess := NewSession(Config{
		FS: vfs,
		Tools: Tools{
			Now: func() time.Time { return time.Date(2026, 12, 24, 10, 0, 0, 0, time.UTC) },
			Hardware: &HardwareOps{
				USBInfo: func() (USBSummary, bool) {
					return USBSummary{Mode: "multi"}, true
				},
				USBStorageStatus: func() (USBStorageStatus, bool) {
					if activeUSB == nil {
						return USBStorageStatus{Present: ejected, Ejected: ejected}, true
					}
					return USBStorageStatus{
						Present:    true,
						Mounted:    true,
						Address:    3,
						Vendor:     "FES",
						Product:    "USBFLASH",
						Label:      "USBSTICK",
						TotalBytes: 64 << 20,
						FreeBytes:  32 << 20,
						Writable:   true,
					}, true
				},
				USBStorageEject: func(context.Context) error {
					activeUSB = nil
					ejected = true
					return nil
				},
			},
		},
	})

	run := func(cmd string) (int, string, string) {
		var out, errBuf bytes.Buffer
		rc := sess.Exec(ctx, cmd, nil, &out, &errBuf)
		return rc, out.String(), errBuf.String()
	}

	// Detached: /usb0 absent from ls / and df.
	if rc, out, _ := run("ls /"); rc != 0 || strings.Contains(out, "usb0") {
		t.Fatalf("detached ls / unexpected: rc=%d out=%q", rc, out)
	}
	if rc, out, _ := run("df"); rc != 0 || strings.Contains(out, "/usb0") {
		t.Fatalf("detached df unexpected: rc=%d out=%q", rc, out)
	}
	if rc, out, _ := run("usb status"); rc != 0 || !strings.Contains(out, "no drive") {
		t.Fatalf("detached usb status unexpected: rc=%d out=%q", rc, out)
	}

	// Attach /usb0.
	activeUSB = usbMem
	if rc, out, _ := run("ls /"); rc != 0 || !strings.Contains(out, "usb0/") {
		t.Fatalf("attached ls / missing usb0/: rc=%d out=%q", rc, out)
	}
	if rc, out, _ := run("df"); rc != 0 || !strings.Contains(out, "/usb0") || !strings.Contains(out, "USBSTICK") {
		t.Fatalf("attached df missing /usb0: rc=%d out=%q", rc, out)
	}
	if rc, out, _ := run("usb status"); rc != 0 || !strings.Contains(out, "mounted (/usb0)") || !strings.Contains(out, "USBSTICK") {
		t.Fatalf("attached usb status unexpected: rc=%d out=%q", rc, out)
	}

	// cp, backup, restore across / and /usb0.
	if rc, _, errS := run("cp /FES/PREFS.JSON /usb0/COPY.JSON"); rc != 0 {
		t.Fatalf("cp to /usb0 failed: rc=%d stderr=%q", rc, errS)
	}
	if got := readMemFileStr(t, usbMem.memFS, "COPY.JSON"); got != `{"theme":"retro"}` {
		t.Fatalf("copied file mismatch: %q", got)
	}
	if rc, _, errS := run("backup /usb0/B.ZIP"); rc != 0 {
		t.Fatalf("backup to /usb0 failed: rc=%d stderr=%q", rc, errS)
	}
	putMemFile(t, rootMem.memFS, "FES/PREFS.JSON", []byte(`{"theme":"changed"}`))
	if rc, _, errS := run("restore /usb0/B.ZIP"); rc != 0 {
		t.Fatalf("restore from /usb0 failed: rc=%d stderr=%q", rc, errS)
	}
	if got := readMemFileStr(t, rootMem.memFS, "FES/PREFS.JSON"); got != `{"theme":"retro"}` {
		t.Fatalf("restore from /usb0 mismatch: %q", got)
	}

	// Protected mount & cross-mount mv rejection.
	if rc, _, errS := run("rm -r /usb0"); rc == 0 || !strings.Contains(strings.ToLower(errS), "protected") {
		t.Fatalf("rm -r /usb0 should fail as protected: rc=%d stderr=%q", rc, errS)
	}
	if rc, _, errS := run("mv /FES/PREFS.JSON /usb0/MOVED.JSON"); rc == 0 || !strings.Contains(errS, "cross-mount") {
		t.Fatalf("cross-mount mv should fail cleanly: rc=%d stderr=%q", rc, errS)
	}

	// Eject unmounts /usb0.
	if rc, out, errS := run("usb eject"); rc != 0 || !strings.Contains(out, "Ejected /usb0") {
		t.Fatalf("usb eject failed: rc=%d out=%q err=%q", rc, out, errS)
	}
	if rc, out, _ := run("ls /"); rc != 0 || strings.Contains(out, "usb0") {
		t.Fatalf("ejected ls / should not contain usb0: rc=%d out=%q", rc, out)
	}
	if rc, out, _ := run("usb status"); rc != 0 || !strings.Contains(out, "ejected") {
		t.Fatalf("ejected usb status unexpected: rc=%d out=%q", rc, out)
	}
}
