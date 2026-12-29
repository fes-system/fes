// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/targetclient"
)

func (s *stubLibraryPersistenceController) SoundFont(_ context.Context, sha string) (protocol.SoundFontStatus, *protocol.APIError) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.soundFonts == nil {
		return protocol.SoundFontStatus{SHA256: sha}, nil
	}
	data, ok := s.soundFonts[sha]
	if !ok {
		return protocol.SoundFontStatus{SHA256: sha}, nil
	}
	return protocol.SoundFontStatus{SHA256: sha, Size: int64(len(data)), Staged: true}, nil
}

func (s *stubLibraryPersistenceController) StageSoundFont(_ context.Context, sha string, size int64, r io.Reader) (protocol.SoundFontStatus, *protocol.APIError) {
	data, err := io.ReadAll(r)
	if err != nil || int64(len(data)) != size {
		return protocol.SoundFontStatus{}, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "short upload"}
	}
	if !protocol.ValidateSoundFontHeader(data) {
		return protocol.SoundFontStatus{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "SoundFont must be a valid RIFF sfbk file"}
	}
	sum := sha256.Sum256(data)
	if hex.EncodeToString(sum[:]) != sha {
		return protocol.SoundFontStatus{}, &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "digest differs"}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.soundFonts == nil {
		s.soundFonts = map[string][]byte{}
	}
	s.soundFonts[sha] = data
	return protocol.SoundFontStatus{SHA256: sha, Size: size, Staged: true}, nil
}

func TestSoundFontHTTPRoutesAndReadOnly(t *testing.T) {
	ctx := context.Background()
	stub, pkgID, _ := newLibraryPersistenceTestStub()
	pc386CoreID := "fes.pc386"
	stub.activeStatus.ObservedCore = &pc386CoreID
	stub.activeStatus.CorePackage.CoreID = pc386CoreID
	stub.activeStatus.CorePackage.ABI = protocol.RuntimeContract{ID: "fes.computer", Major: 1, Minor: 1}
	stub.soundFonts = map[string][]byte{}

	sfBytes := bytes.Repeat([]byte{0x44}, 1024)
	copy(sfBytes[0:4], "RIFF")
	copy(sfBytes[8:12], "sfbk")
	sum := sha256.Sum256(sfBytes)
	sfSHA := hex.EncodeToString(sum[:])

	srv := httptest.NewServer(newDevMux(http.NotFoundHandler(), stub, stub, nil, false, "secret", false, 0))
	defer srv.Close()
	u, _ := url.Parse(srv.URL)
	client := targetclient.NewClient(u, "secret", srv.Client())

	probeAbsent, err := client.SoundFont(ctx, sfSHA)
	if err != nil || probeAbsent.Staged || probeAbsent.SHA256 != sfSHA {
		t.Fatalf("SoundFont(absent) = %+v err=%v", probeAbsent, err)
	}
	if _, err := client.StageSoundFont(ctx, strings.Repeat("f", 64), int64(len(sfBytes)), bytes.NewReader(sfBytes)); err == nil {
		t.Fatal("expected digest mismatch")
	} else {
		var apiErr *protocol.APIError
		if !errors.As(err, &apiErr) || apiErr.Code != protocol.CodeDigestMismatch {
			t.Fatalf("want CodeDigestMismatch, got %v", err)
		}
	}
	staged, err := client.StageSoundFont(ctx, sfSHA, int64(len(sfBytes)), bytes.NewReader(sfBytes))
	if err != nil || !staged.Staged || staged.Size != int64(len(sfBytes)) {
		t.Fatalf("StageSoundFont = %+v err=%v", staged, err)
	}
	probePresent, err := client.SoundFont(ctx, sfSHA)
	if err != nil || !probePresent.Staged || probePresent.Size != int64(len(sfBytes)) {
		t.Fatalf("SoundFont(present) = %+v err=%v", probePresent, err)
	}

	// MIDI headers round-trip on LoadLibraryMachineCore.
	trueVal := true
	if _, err := client.LoadLibraryMachineCore(ctx, 5, strings.NewReader("fcore"), pkgID, protocol.LibraryMachineBinding{
		GameID:      "doom-gm",
		MidiEnabled: &trueVal,
		SoundFont:   &protocol.StagedSoundFont{SHA256: sfSHA, Size: int64(len(sfBytes))},
	}); err != nil {
		t.Fatalf("LoadLibraryMachineCore with MIDI: %v", err)
	}
	if stub.lastMachine.MidiEnabled == nil || !*stub.lastMachine.MidiEnabled ||
		stub.lastMachine.SoundFont == nil || stub.lastMachine.SoundFont.SHA256 != sfSHA {
		t.Fatalf("MIDI headers did not round-trip: %+v", stub.lastMachine)
	}

	// ReadOnly server allows probe but rejects upload with 404.
	roSrv := httptest.NewServer(newDevMux(http.NotFoundHandler(), stub, stub, nil, true, "secret", false, 0))
	defer roSrv.Close()
	roURL, _ := url.Parse(roSrv.URL)
	roClient := targetclient.NewClient(roURL, "secret", roSrv.Client())
	if _, err := roClient.SoundFont(ctx, sfSHA); err != nil {
		t.Fatalf("readOnly SoundFont probe failed: %v", err)
	}
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, roSrv.URL+"/v1/library/soundfonts", bytes.NewReader(sfBytes))
	req.Header.Set("Authorization", "Bearer secret")
	req.Header.Set("Content-Type", "application/octet-stream")
	req.Header.Set(protocol.SoundFontHeader, sfSHA)
	resp, err := roSrv.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("readOnly stage returned %d, want 404", resp.StatusCode)
	}
	stageReq, _ := http.NewRequest(http.MethodPost, roSrv.URL+"/v1/library/soundfonts", nil)
	if !isKitLeaseGuardedRoute(stageReq) {
		t.Fatal("POST /v1/library/soundfonts must be lease-gated")
	}
	probeReq, _ := http.NewRequest(http.MethodPost, roSrv.URL+"/v1/library/soundfonts/probe", nil)
	if isKitLeaseGuardedRoute(probeReq) {
		t.Fatal("POST /v1/library/soundfonts/probe must remain read-only")
	}
}
