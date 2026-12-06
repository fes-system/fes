//go:build linux

package btagent

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"
)

func TestSwitch2UInputGamepadDescriptorAndEvents(t *testing.T) {
	path := filepath.Join(t.TempDir(), "uinput")
	if err := os.WriteFile(path, nil, 0o600); err != nil {
		t.Fatal(err)
	}

	var calls [][2]uintptr
	ioctl := func(_ uintptr, req, val uintptr) error {
		calls = append(calls, [2]uintptr{req, val})
		return nil
	}

	pad, err := createSwitch2UInputGamepad(path, ioctl)
	if err != nil {
		t.Fatal(err)
	}

	desc, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(desc) != 1116 {
		t.Fatalf("uinput_user_dev len = %d, want 1116", len(desc))
	}
	if !bytes.HasPrefix(desc, []byte(switch2ProName+"\x00")) {
		t.Fatalf("descriptor name = %q", bytes.TrimRight(desc[:80], "\x00"))
	}
	if got := binary.LittleEndian.Uint16(desc[80:]); got != sw2BusBluetooth {
		t.Fatalf("bustype = 0x%04x, want BUS_BLUETOOTH", got)
	}
	if got := binary.LittleEndian.Uint16(desc[82:]); got != nintendoVendorID {
		t.Fatalf("vendor = 0x%04x, want 0x%04x", got, nintendoVendorID)
	}
	if got := binary.LittleEndian.Uint16(desc[84:]); got != switch2ProProductID {
		t.Fatalf("product = 0x%04x, want 0x%04x", got, switch2ProProductID)
	}

	// Verify UI_DEV_CREATE was called after capabilities + descriptor.
	if len(calls) == 0 || calls[len(calls)-1][0] != sw2UIDevCreate {
		t.Fatalf("last ioctl before create = %v, want UI_DEV_CREATE", calls)
	}

	// Capture written event records cleanly via custom writer.
	var records bytes.Buffer
	pad.write = records.Write
	if err := pad.Update(switch2InputReport{Buttons: sw2BtnB | sw2BtnHome | sw2BtnCapture}, -32767, 0, 0, 0); err != nil {
		t.Fatal(err)
	}
	recLen := sw2TimevalSize + 8
	// 3 keys + 1 axis + 1 SYN_REPORT = 5 records
	if records.Len() != 5*recLen {
		t.Fatalf("event batch bytes = %d, want %d", records.Len(), 5*recLen)
	}
	sawCapture := false
	for off := 0; off+recLen <= records.Len(); off += recLen {
		evType := binary.LittleEndian.Uint16(records.Bytes()[off+sw2TimevalSize:])
		evCode := binary.LittleEndian.Uint16(records.Bytes()[off+sw2TimevalSize+2:])
		evVal := int32(binary.LittleEndian.Uint32(records.Bytes()[off+sw2TimevalSize+4:]))
		if evType == sw2EvKey && evCode == 167 && evVal == 1 {
			sawCapture = true
		}
	}
	if !sawCapture {
		t.Fatal("expected KEY_RECORD (167) key-down event for sw2BtnCapture")
	}

	records.Reset()
	if err := pad.ReleaseAll(); err != nil {
		t.Fatal(err)
	}
	// Release of 3 keys + 1 axis + SYN_REPORT = 5 records
	if records.Len() != 5*recLen {
		t.Fatalf("release batch bytes = %d, want %d", records.Len(), 5*recLen)
	}

	if err := pad.Close(); err != nil {
		t.Fatal(err)
	}
	if calls[len(calls)-1][0] != sw2UIDevDestroy {
		t.Fatalf("expected UI_DEV_DESTROY on Close, got 0x%x", calls[len(calls)-1][0])
	}
}
