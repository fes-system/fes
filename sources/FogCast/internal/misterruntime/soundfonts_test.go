package misterruntime

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

func makeTestSf2(tag byte) ([]byte, string) {
	data := append([]byte("RIFF\x10\x00\x00\x00sfbk"), bytes.Repeat([]byte{tag}, 16)...)
	sum := sha256.Sum256(data)
	return data, hex.EncodeToString(sum[:])
}

func TestSoundFontStageProbeEvictAndResolve(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	root := t.TempDir()
	r := NewRuntime(nil, "", time.Millisecond, time.Second, WithSoundFontRoot(root))

	// User-placed default.sf2 must never be evicted.
	defaultPath := filepath.Join(root, "default.sf2")
	defaultData, _ := makeTestSf2(0x7f)
	if err := os.WriteFile(defaultPath, defaultData, 0o600); err != nil {
		t.Fatal(err)
	}

	// Non-SF2 header rejected before rename.
	bad := []byte("RIFF\x10\x00\x00\x00WAVE1234567890")
	badSum := sha256.Sum256(bad)
	if _, err := r.StageSoundFont(ctx, hex.EncodeToString(badSum[:]), int64(len(bad)), bytes.NewReader(bad)); err == nil || err.Code != protocol.CodeBadRequest {
		t.Fatalf("bad header err = %v", err)
	}

	// Digest mismatch rejected.
	sf0, _ := makeTestSf2(0)
	if _, err := r.StageSoundFont(ctx, strings.Repeat("1", 64), int64(len(sf0)), bytes.NewReader(sf0)); err == nil || err.Code != protocol.CodeDigestMismatch {
		t.Fatalf("digest mismatch err = %v", err)
	}

	// Stage 5 distinct SoundFonts -> only the newest 4 <sha>.sf2 stay, default.sf2 untouched.
	var shas []string
	for i := 0; i < 5; i++ {
		data, sha := makeTestSf2(byte(i + 1))
		st, err := r.StageSoundFont(ctx, sha, int64(len(data)), bytes.NewReader(data))
		if err != nil || !st.Staged || st.Size != int64(len(data)) {
			t.Fatalf("stage %d = %+v %v", i, st, err)
		}
		shas = append(shas, sha)
		old := time.Now().Add(time.Duration(i-10) * time.Minute)
		_ = os.Chtimes(filepath.Join(root, sha+".sf2"), old, old)
	}
	if _, err := os.Stat(defaultPath); err != nil {
		t.Fatalf("default.sf2 was evicted: %v", err)
	}
	if st, err := r.SoundFont(ctx, shas[0]); err != nil || st.Staged {
		t.Fatalf("oldest SoundFont should be evicted: %+v %v", st, err)
	}
	if st, err := r.SoundFont(ctx, shas[4]); err != nil || !st.Staged {
		t.Fatalf("newest SoundFont missing: %+v %v", st, err)
	}

	// Resolve binding cases.
	on, off := true, false
	if req, err := r.resolveStagedSoundFont(&protocol.LibraryMachineBinding{GameID: "doom"}); err != nil || req != nil {
		t.Fatalf("unset midi = %+v %v", req, err)
	}
	if req, err := r.resolveStagedSoundFont(&protocol.LibraryMachineBinding{GameID: "doom", MidiEnabled: &off}); err != nil || req == nil || req.Enabled {
		t.Fatalf("disabled midi = %+v %v", req, err)
	}
	if req, err := r.resolveStagedSoundFont(&protocol.LibraryMachineBinding{GameID: "doom", MidiEnabled: &on}); err != nil || req == nil || !req.Enabled || req.SoundFontPath != "" {
		t.Fatalf("auto-discover midi = %+v %v", req, err)
	}
	binding := protocol.LibraryMachineBinding{GameID: "doom", MidiEnabled: &on, SoundFont: &protocol.StagedSoundFont{SHA256: shas[4]}}
	if req, err := r.resolveStagedSoundFont(&binding); err != nil || req == nil || !req.Enabled || req.SoundFontPath != filepath.Join(root, shas[4]+".sf2") || binding.SoundFont.Size != int64(len(sf0)) {
		t.Fatalf("explicit staged midi = %+v binding=%+v err=%v", req, binding.SoundFont, err)
	}
	// Corrupt staged file is deleted and reports CodeDigestMismatch.
	corruptPath := filepath.Join(root, shas[4]+".sf2")
	corruptData, _ := makeTestSf2(0xee)
	if err := os.WriteFile(corruptPath, corruptData, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := r.resolveStagedSoundFont(&protocol.LibraryMachineBinding{GameID: "doom", MidiEnabled: &on, SoundFont: &protocol.StagedSoundFont{SHA256: shas[4]}}); err == nil || err.Code != protocol.CodeDigestMismatch {
		t.Fatalf("corrupt staged err = %v", err)
	}
	if _, err := os.Stat(corruptPath); !os.IsNotExist(err) {
		t.Fatalf("corrupt file was not removed: %v", err)
	}
}
