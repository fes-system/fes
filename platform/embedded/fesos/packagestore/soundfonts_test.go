// SPDX-License-Identifier: GPL-3.0-or-later

package packagestore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
)

func makeFakeSF2(seed byte, size int) ([]byte, string) {
	b := bytes.Repeat([]byte{seed}, size)
	copy(b[0:4], "RIFF")
	copy(b[8:12], "sfbk")
	sum := sha256.Sum256(b)
	return b, hex.EncodeToString(sum[:])
}

func TestSoundFontStageProbeEvictAndDiscover(t *testing.T) {
	ctx := context.Background()
	rawFS := newWritableMemFS(64 << 20)
	lease := &uploadTestLease{r: sdcontrol.Receipt{Owner: 11, Generation: 2, Active: true, Prepared: true}}
	store, err := New(rawFS, lease)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetSoundFontsRoot(FESData3SoundFontsRoot); err != nil {
		t.Fatal(err)
	}

	// Place user-owned files; eviction must never remove them.
	userDefault, _ := makeFakeSF2(0x11, 2048)
	userOther, _ := makeFakeSF2(0x12, 2048)
	rawFS.files[FESData3SoundFontsRoot+"/default.sf2"] = &fstest.MapFile{Data: userDefault}
	rawFS.files[FESData3SoundFontsRoot+"/aaa_user.sf2"] = &fstest.MapFile{Data: userOther}

	// default.sf2 wins over lexicographically earlier aaa_user.sf2.
	found, ok, err := store.DiscoverDefaultSoundFont(ctx)
	if err != nil || !ok || found != FESData3SoundFontsRoot+"/default.sf2" {
		t.Fatalf("DiscoverDefaultSoundFont = %q %t %v", found, ok, err)
	}

	// Bad RIFF header rejected with ErrInvalidSoundFont.
	bad := bytes.Repeat([]byte{'X'}, 1024)
	badSum := sha256.Sum256(bad)
	if _, err := store.StageSoundFont(ctx, hex.EncodeToString(badSum[:]), int64(len(bad)), bytes.NewReader(bad)); !errors.Is(err, ErrInvalidSoundFont) {
		t.Fatalf("expected ErrInvalidSoundFont, got %v", err)
	}

	// Stage 5 valid SoundFonts; oldest host-staged file is evicted, user files stay.
	var shas []string
	for i := 0; i < 5; i++ {
		data, sha := makeFakeSF2(byte(0x20+i), 4096)
		shas = append(shas, sha)
		st, err := store.StageSoundFont(ctx, sha, int64(len(data)), bytes.NewReader(data))
		if err != nil || !st.Staged || st.Size != int64(len(data)) {
			t.Fatalf("StageSoundFont[%d] = %+v err=%v", i, st, err)
		}
	}
	if st, err := store.ProbeSoundFont(ctx, shas[0]); err != nil || st.Staged {
		t.Fatalf("expected oldest staged SoundFont evicted, got %+v err=%v", st, err)
	}
	if st, err := store.ProbeSoundFont(ctx, shas[4]); err != nil || !st.Staged {
		t.Fatalf("expected newest staged SoundFont present, got %+v err=%v", st, err)
	}
	if _, err := fs.Stat(rawFS, FESData3SoundFontsRoot+"/default.sf2"); err != nil {
		t.Fatalf("eviction removed user default.sf2: %v", err)
	}
	if _, err := fs.Stat(rawFS, FESData3SoundFontsRoot+"/aaa_user.sf2"); err != nil {
		t.Fatalf("eviction removed user aaa_user.sf2: %v", err)
	}

	// LoadStagedSoundFont streams full file through parse and verifies SHA-256.
	var readBack []byte
	gotSize, err := store.LoadStagedSoundFont(ctx, shas[4], func(r io.Reader, size int64) error {
		var rErr error
		readBack, rErr = io.ReadAll(r)
		return rErr
	})
	if err != nil || gotSize != 4096 || len(readBack) != 4096 {
		t.Fatalf("LoadStagedSoundFont = size=%d len=%d err=%v", gotSize, len(readBack), err)
	}

	// Digest mismatch & short upload.
	validSF2, validSHA := makeFakeSF2(0x77, 1024)
	if _, err := store.StageSoundFont(ctx, strings.Repeat("f", 64), int64(len(validSF2)), bytes.NewReader(validSF2)); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch, got %v", err)
	}
	if _, err := store.StageSoundFont(ctx, validSHA, int64(len(validSF2)), bytes.NewReader(validSF2[:512])); !errors.Is(err, ErrTransferFailed) {
		t.Fatalf("expected ErrTransferFailed, got %v", err)
	}

	// Corrupt staged file is deleted and returns ErrDigestMismatch.
	corruptData, err := fs.ReadFile(rawFS, store.SoundFontPath(shas[4]))
	if err != nil {
		t.Fatal(err)
	}
	corruptData[100] ^= 0xff
	if err := rawFS.ReplaceFile(ctx, store.SoundFontPath(shas[4]), corruptData); err != nil {
		t.Fatal(err)
	}
	if _, err := store.LoadStagedSoundFont(ctx, shas[4], func(r io.Reader, size int64) error {
		_, err := io.ReadAll(r)
		return err
	}); !errors.Is(err, ErrDigestMismatch) {
		t.Fatalf("expected ErrDigestMismatch on corrupt file, got %v", err)
	}
	if st, err := store.ProbeSoundFont(ctx, shas[4]); err != nil || st.Staged {
		t.Fatalf("expected corrupt SoundFont deleted, got %+v err=%v", st, err)
	}

	// Remove default.sf2 -> falls back to lexicographically first *.sf2.
	if err := rawFS.RemoveFile(ctx, FESData3SoundFontsRoot+"/default.sf2"); err != nil {
		t.Fatal(err)
	}
	found2, ok, err := store.DiscoverDefaultSoundFont(ctx)
	if err != nil || !ok || found2 != FESData3SoundFontsRoot+"/aaa_user.sf2" {
		t.Fatalf("DiscoverDefaultSoundFont fallback = %q %t %v", found2, ok, err)
	}

	// LoadSoundFontFile reads user SF2 header cleanly.
	var userRead int
	if err := store.LoadSoundFontFile(ctx, found2, func(r io.Reader, size int64) error {
		b, err := io.ReadAll(r)
		userRead = len(b)
		return err
	}); err != nil || userRead != len(userOther) {
		t.Fatalf("LoadSoundFontFile = len=%d err=%v", userRead, err)
	}
}
