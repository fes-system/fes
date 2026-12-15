// SPDX-License-Identifier: GPL-3.0-or-later

package bootconfig

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"testing"

	"github.com/fes-system/fes/platform/embedded/tamago/storagepolicy"
)

type mockTrialFS struct {
	mockWritableFS
	removeErr error
}

func (m *mockTrialFS) RemoveFile(_ context.Context, name string) error {
	if m.removeErr != nil {
		return m.removeErr
	}
	if _, ok := m.files[name]; !ok {
		return fs.ErrNotExist
	}
	delete(m.files, name)
	return nil
}

func TestParseAndEncodeTrialContract(t *testing.T) {
	sha := strings.Repeat("a1b2c3d4", 8)
	raw := []byte(fmt.Sprintf("# comment\r\nformat = 1\r\nstate = pending\r\nattempts = 1\r\nsha256 = %s\r\n", sha))
	parsed, err := ParseTrial(raw)
	if err != nil {
		t.Fatalf("ParseTrial: %v", err)
	}
	want := TrialConfig{State: TrialStatePending, Attempts: 1, SHA256: sha}
	if parsed != want {
		t.Fatalf("ParseTrial = %+v, want %+v", parsed, want)
	}
	enc, err := EncodeTrial(parsed)
	if err != nil {
		t.Fatalf("EncodeTrial: %v", err)
	}
	rt, err := ParseTrial(enc)
	if err != nil || rt != want {
		t.Fatalf("round-trip = (%+v, %v)", rt, err)
	}

	invalid := []struct {
		name string
		raw  string
	}{
		{"empty", ""},
		{"oversized", strings.Repeat(" ", TrialMaxBytes+1)},
		{"bad-format", fmt.Sprintf("format=2\nstate=pending\nattempts=1\nsha256=%s\n", sha)},
		{"bad-state", fmt.Sprintf("format=1\nstate=confirmed\nattempts=1\nsha256=%s\n", sha)},
		{"pending-zero", fmt.Sprintf("format=1\nstate=pending\nattempts=0\nsha256=%s\n", sha)},
		{"rolledback-nonzero", fmt.Sprintf("format=1\nstate=rolled_back\nattempts=1\nsha256=%s\n", sha)},
		{"attempts-range", fmt.Sprintf("format=1\nstate=armed\nattempts=4\nsha256=%s\n", sha)},
		{"uppercase-sha", fmt.Sprintf("format=1\nstate=armed\nattempts=1\nsha256=%s\n", strings.ToUpper(sha))},
		{"short-sha", "format=1\nstate=armed\nattempts=1\nsha256=abcd\n"},
		{"duplicate-key", fmt.Sprintf("format=1\nstate=armed\nstate=pending\nattempts=1\nsha256=%s\n", sha)},
		{"unknown-key", fmt.Sprintf("format=1\nstate=armed\nattempts=1\nextra=1\nsha256=%s\n", sha)},
	}
	for _, tc := range invalid {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := ParseTrial([]byte(tc.raw)); !errors.Is(err, ErrInvalidTrial) {
				t.Fatalf("ParseTrial(%s) = %v, want ErrInvalidTrial", tc.name, err)
			}
		})
	}
}

func TestTrialLoadSaveClearAndFATRoundTrip(t *testing.T) {
	ctx := context.Background()
	fsys := &mockTrialFS{}
	sha := strings.Repeat("0123456789abcdef", 4)

	if _, present, err := LoadTrial(fsys); err != nil || present {
		t.Fatalf("missing LoadTrial = (%v, %v)", present, err)
	}
	if cleared, err := ClearTrial(ctx, fsys); err != nil || cleared {
		t.Fatalf("missing ClearTrial = (%v, %v)", cleared, err)
	}

	in := TrialConfig{State: TrialStatePending, Attempts: DefaultTrialAttempts, SHA256: sha}
	if err := SaveTrial(ctx, fsys, in); err != nil {
		t.Fatalf("SaveTrial create: %v", err)
	}
	got, present, err := LoadTrial(fsys)
	if err != nil || !present || got != in {
		t.Fatalf("LoadTrial after Save = (%+v, %v, %v)", got, present, err)
	}

	in2 := TrialConfig{State: TrialStateArmed, Attempts: 0, SHA256: sha}
	if err := SaveTrial(ctx, fsys, in2); err != nil {
		t.Fatalf("SaveTrial replace: %v", err)
	}
	if cleared, err := ClearTrial(ctx, fsys); err != nil || !cleared {
		t.Fatalf("ClearTrial present = (%v, %v)", cleared, err)
	}
	if _, present, err := LoadTrial(fsys); err != nil || present {
		t.Fatalf("post-clear LoadTrial = (%v, %v)", present, err)
	}

	// Real storagepolicy dual-boot FAT volume round-trip.
	card := newDualBootFATCard(t)
	seed, err := storagepolicy.MountAppliance(ctx, card, storagepolicy.AppliancePolicy{AllowAdditionalPartitions: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := seed.MkdirAll(ctx, "FES"); err != nil {
		t.Fatal(err)
	}
	if err := seed.CreateFile(ctx, "u-boot.itb", []byte("selector")); err != nil {
		t.Fatal(err)
	}
	if err := seed.CreateFile(ctx, "FES/UPLOAD.BIN", []byte("tamago")); err != nil {
		t.Fatal(err)
	}
	vol, err := storagepolicy.MountAppliance(ctx, card, storagepolicy.DualBootAppliancePolicy())
	if err != nil {
		t.Fatal(err)
	}
	if err := SaveTrial(ctx, vol, in); err != nil {
		t.Fatalf("SaveTrial on storagepolicy.Volume: %v", err)
	}
	if err := vol.Flush(); err != nil {
		t.Fatal(err)
	}
	remounted, err := vol.Remount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	gotFAT, presentFAT, err := LoadTrial(remounted)
	if err != nil || !presentFAT || gotFAT != in {
		t.Fatalf("remounted LoadTrial = (%+v, %v, %v)", gotFAT, presentFAT, err)
	}
	if cleared, err := ClearTrial(ctx, remounted); err != nil || !cleared {
		t.Fatalf("ClearTrial on storagepolicy.Volume = (%v, %v)", cleared, err)
	}
	if err := remounted.Flush(); err != nil {
		t.Fatal(err)
	}
	remounted2, err := remounted.Remount(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, present2, err := LoadTrial(remounted2); err != nil || present2 {
		t.Fatalf("after ClearTrial LoadTrial = (%v, %v)", present2, err)
	}
}
