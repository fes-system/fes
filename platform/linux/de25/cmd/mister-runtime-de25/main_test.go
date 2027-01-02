// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

package main

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/de25runtime/adv7513"
	"github.com/fes-system/fes/platform/linux/de25/backupstore"
	"github.com/fes-system/fes/platform/linux/de25/de25engine"
	"github.com/fes-system/fes/sources/software/edid"
	"github.com/fes-system/fes/sources/software/protocol"
)

type fakeEDIDDevice struct {
	status     adv7513.LinkStatus
	statusErr  error
	raw        []byte
	readErr    error
	readCalled bool
}

func (f *fakeEDIDDevice) Status(_ context.Context) (adv7513.LinkStatus, error) {
	return f.status, f.statusErr
}

func (f *fakeEDIDDevice) ReadEDID(_ context.Context) (*edid.EDID, []byte, error) {
	f.readCalled = true
	if f.readErr != nil {
		return nil, nil, f.readErr
	}
	return nil, f.raw, nil
}

func TestReadDisplayEDID(t *testing.T) {
	ctx := context.Background()

	t.Run("hpd_low_returns_none", func(t *testing.T) {
		dev := &fakeEDIDDevice{status: adv7513.LinkStatus{HPD: false}}
		got, err := readDisplayEDID(ctx, dev)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got.Result != "none" || got.EDIDHex != "" || dev.readCalled {
			t.Fatalf("got=%+v readCalled=%v, want none without ReadEDID", got, dev.readCalled)
		}
	})

	t.Run("complete_returns_lowercase_hex", func(t *testing.T) {
		raw := []byte{0x00, 0xFF, 0xAB, 0xCD}
		dev := &fakeEDIDDevice{status: adv7513.LinkStatus{HPD: true}, raw: raw}
		got, err := readDisplayEDID(ctx, dev)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got.Result != "complete" || got.EDIDHex != hex.EncodeToString(raw) {
			t.Fatalf("got=%+v, want complete/%s", got, hex.EncodeToString(raw))
		}
	})

	t.Run("timeout_returns_no_acknowledge", func(t *testing.T) {
		dev := &fakeEDIDDevice{
			status:  adv7513.LinkStatus{HPD: true},
			readErr: fmt.Errorf("poll: %w", adv7513.ErrTimeout),
		}
		got, err := readDisplayEDID(ctx, dev)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got.Result != "no_acknowledge" || got.EDIDHex != "" {
			t.Fatalf("got=%+v, want no_acknowledge", got)
		}
	})

	t.Run("empty_raw_returns_no_acknowledge", func(t *testing.T) {
		dev := &fakeEDIDDevice{status: adv7513.LinkStatus{HPD: true}, raw: nil}
		got, err := readDisplayEDID(ctx, dev)
		if err != nil {
			t.Fatalf("unexpected err: %v", err)
		}
		if got.Result != "no_acknowledge" || got.EDIDHex != "" {
			t.Fatalf("got=%+v, want no_acknowledge", got)
		}
	})

	t.Run("bus_error_propagates", func(t *testing.T) {
		want := errors.New("i2c failure")
		dev := &fakeEDIDDevice{status: adv7513.LinkStatus{HPD: true}, readErr: want}
		if _, err := readDisplayEDID(ctx, dev); !errors.Is(err, want) {
			t.Fatalf("err=%v, want %v", err, want)
		}
	})

	t.Run("status_error_propagates", func(t *testing.T) {
		want := errors.New("status failure")
		dev := &fakeEDIDDevice{statusErr: want}
		if _, err := readDisplayEDID(ctx, dev); !errors.Is(err, want) {
			t.Fatalf("err=%v, want %v", err, want)
		}
	})
}

func TestOpenBackupStoreAndEngineWiring(t *testing.T) {
	if _, err := openBackupStore("relative/path"); !errors.Is(err, backupstore.ErrInvalidArgument) {
		t.Fatalf("relative root err=%v, want ErrInvalidArgument", err)
	}
	store, err := openBackupStore(filepath.Join(t.TempDir(), "backups"))
	if err != nil {
		t.Fatalf("openBackupStore: %v", err)
	}
	cfg := de25engine.Config{
		SaveBackup: store.SaveBackup,
	}
	pkgID := strings.Repeat("a", 64)
	payload := []byte("sram-bytes")
	status, err := cfg.SaveBackup(context.Background(), "fes.snes", pkgID, 1, 0, payload)
	if err != nil {
		t.Fatalf("cfg.SaveBackup: %v", err)
	}
	if status.Unit != 0 || status.State != protocol.MediaUnitReady || !status.CanSave() {
		t.Fatalf("status=%+v", status)
	}
	got, err := store.Load("fes.snes", pkgID, 0)
	if err != nil || !bytes.Equal(got, payload) {
		t.Fatalf("Load: got=%q err=%v", got, err)
	}
}
