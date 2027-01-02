// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

package main

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"testing"

	"github.com/fes-system/fes/platform/de25runtime/adv7513"
	"github.com/fes-system/fes/sources/software/edid"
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
