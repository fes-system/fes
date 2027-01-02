// SPDX-License-Identifier: GPL-3.0-or-later

package de25engine

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/audiotap"
	"github.com/fes-system/fes/platform/de25runtime/prshell"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"golang.org/x/sys/unix"
)

type fakeAudioTap struct {
	seq     atomic.Uint32
	payload []byte
	lastSeq atomic.Uint32
	err     *protocol.APIError
}

func (f *fakeAudioTap) CaptureAudio(_ context.Context, afterSeq uint32) (protocol.CapturedAudio, *protocol.APIError) {
	f.lastSeq.Store(afterSeq)
	if f.err != nil {
		return protocol.CapturedAudio{}, f.err
	}
	seq := f.seq.Add(1)
	return protocol.CapturedAudio{
		Meta: protocol.AudioChunkMetadata{
			Source:        "fpga_fifo",
			SampleRate:    48000,
			Channels:      2,
			SampleFormat:  "s16le",
			Frames:        uint32(len(f.payload) / 4),
			FirstSequence: seq,
			Sequence:      seq,
			MonotonicNS:   123456,
		},
		Data: f.payload,
	}, nil
}

type failingBackupShell struct {
	fakeShell
	backupErr  error
	backupData []byte
}

func (s *failingBackupShell) ReadBackup(context.Context) ([]byte, error) {
	if s.backupErr != nil {
		return nil, s.backupErr
	}
	return s.backupData, nil
}

func TestCaptureAudioOverUnixSocketWithSealedMemfd(t *testing.T) {
	pcm := bytes.Repeat([]byte{0x11, 0x22, 0x33, 0x44}, 8)
	tap := &fakeAudioTap{payload: pcm}
	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		AudioTap:       tap,
		SkipBoardCheck: true,
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	sockPath := filepath.Join(t.TempDir(), "runtime.sock")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	serveErr := make(chan error, 1)
	go func() {
		serveErr <- ServeUnix(ctx, sockPath, eng)
	}()
	deadline := time.Now().Add(2 * time.Second)
	for {
		if _, statErr := os.Stat(sockPath); statErr == nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for Unix socket")
		}
		time.Sleep(10 * time.Millisecond)
	}

	uc, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		t.Fatalf("DialUnix: %v", err)
	}
	defer func() { _ = uc.Close() }()
	if _, err := uc.Write([]byte(`{"protocol":2,"operation":"capture_audio","after_seq":7}` + "\n")); err != nil {
		t.Fatalf("Write request: %v", err)
	}

	buf := make([]byte, MaxLineBytes)
	oob := make([]byte, unix.CmsgSpace(4))
	n, oobn, _, _, err := uc.ReadMsgUnix(buf, oob)
	if err != nil {
		t.Fatalf("ReadMsgUnix: %v", err)
	}
	var resp Response
	line, _, err := bufio.NewReader(bytes.NewReader(buf[:n])).ReadLine()
	if err != nil {
		t.Fatalf("ReadLine: %v", err)
	}
	if err := json.Unmarshal(line, &resp); err != nil {
		t.Fatalf("Unmarshal response: %v (line=%q)", err, line)
	}
	if !resp.OK || resp.AudioCapture == nil {
		t.Fatalf("unexpected response: %+v", resp)
	}
	if resp.AudioCapture.Source != "fpga_fifo" || resp.AudioCapture.SampleRate != 48000 ||
		resp.AudioCapture.Channels != 2 || resp.AudioCapture.SampleFormat != "s16le" ||
		resp.AudioCapture.Frames != 8 || resp.AudioCapture.ByteCount != len(pcm) ||
		resp.AudioCapture.Sequence != 1 || tap.lastSeq.Load() != 7 {
		t.Fatalf("unexpected audio_capture metadata: %+v (after_seq=%d)", resp.AudioCapture, tap.lastSeq.Load())
	}

	scms, err := unix.ParseSocketControlMessage(oob[:oobn])
	if err != nil || len(scms) != 1 {
		t.Fatalf("ParseSocketControlMessage: scms=%d err=%v", len(scms), err)
	}
	fds, err := unix.ParseUnixRights(&scms[0])
	if err != nil || len(fds) != 1 {
		t.Fatalf("ParseUnixRights: fds=%v err=%v", fds, err)
	}
	fd := fds[0]
	defer func() { _ = unix.Close(fd) }()
	seals, err := unix.FcntlInt(uintptr(fd), unix.F_GET_SEALS, 0)
	if err != nil || seals&sealedMemfdSeals != sealedMemfdSeals {
		t.Fatalf("memfd seals = %#x err=%v, want %#x", seals, err, sealedMemfdSeals)
	}
	f := os.NewFile(uintptr(fd), "audio-memfd")
	gotPCM, err := io.ReadAll(f)
	if err != nil || !bytes.Equal(gotPCM, pcm) {
		t.Fatalf("memfd PCM mismatch: len=%d err=%v", len(gotPCM), err)
	}

	// Engine without AudioTap returns unsupported_interface.
	noAudio, err := New(Config{FPGA: newFakeFPGA(), SkipBoardCheck: true})
	if err != nil {
		t.Fatal(err)
	}
	errResp := noAudio.Handle(ctx, Request{Protocol: 2, Operation: "capture_audio"})
	if errResp.OK || errResp.Error == nil || errResp.Error.Code != "unsupported_interface" {
		t.Fatalf("expected unsupported_interface without AudioTap, got %+v", errResp)
	}
	// Protocol mismatch on capture_audio must return unsupported_protocol with no FD.
	ucBad, err := net.DialUnix("unix", nil, &net.UnixAddr{Name: sockPath, Net: "unix"})
	if err != nil {
		t.Fatalf("DialUnix bad proto: %v", err)
	}
	if _, err := ucBad.Write([]byte(`{"protocol":1,"operation":"capture_audio"}` + "\n")); err != nil {
		t.Fatalf("Write bad proto: %v", err)
	}
	nb, oobnb, _, _, err := ucBad.ReadMsgUnix(buf, oob)
	_ = ucBad.Close()
	if err != nil {
		t.Fatalf("ReadMsgUnix bad proto: %v", err)
	}
	if oobnb != 0 {
		t.Fatalf("expected no FD on unsupported_protocol, got oobn=%d", oobnb)
	}
	var badResp Response
	badLine, _, err := bufio.NewReader(bytes.NewReader(buf[:nb])).ReadLine()
	if err != nil || json.Unmarshal(badLine, &badResp) != nil || badResp.OK || badResp.Error == nil || badResp.Error.Code != "unsupported_protocol" {
		t.Fatalf("expected unsupported_protocol, got %q err=%v", badLine, err)
	}

	cancel()
	<-serveErr
}

type liveAudioShell struct {
	fakeShell
	samples []int16
}

func (s *liveAudioShell) ReadAudioCapturePCM(dst []int16, _ bool) (int, prshell.AudioCaptureStatus) {
	if len(s.samples) == 0 {
		return 0, prshell.AudioCaptureOK
	}
	n := copy(dst, s.samples)
	return n / 2, prshell.AudioCaptureOK
}

func TestAudioTapReadsActiveShellFIFOAndStopsCleanly(t *testing.T) {
	ctx := context.Background()
	rbf := []byte{0x10, 0x20, 0x30, 0x40}
	insp := testMiSTerInspection(t, rbf)
	shell := &liveAudioShell{samples: make([]int16, 256)}
	for i := range shell.samples {
		shell.samples[i] = int16(i + 1)
	}
	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		OpenShell:      func(context.Context) (ShellSession, error) { return shell, nil },
		BuildOverlay:   func() ([]byte, error) { return []byte("DTBO"), nil },
		ReadFile:       func(string) ([]byte, error) { return rbf, nil },
		InspectPackage: func(string) (corepackage.Inspection, error) { return insp, nil },
		SkipBoardCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	tap := audiotap.New(audiotap.Config{
		FIFOReader:   eng.ReadAudioCapturePCM,
		CoreMetaFunc: eng.ActiveCoreMeta,
	})
	eng.SetAudioTap(tap)
	defer tap.Stop()

	if _, st := eng.ReadAudioCapturePCM(make([]int16, 4), false); st != prshell.AudioCaptureUnavailable {
		t.Fatalf("expected unavailable when idle, got %v", st)
	}
	lr := eng.LoadCore(ctx, Request{Protocol: 2, Operation: "load_core", PackagePath: "/var/lib/fes/pkg", PackageID: insp.PackageID})
	if !lr.OK {
		t.Fatalf("LoadCore failed: %+v", lr)
	}
	coreID, pkgID, gen := eng.ActiveCoreMeta()
	if coreID != insp.Descriptor.Core.ID || pkgID != insp.PackageID || gen != *lr.Generation {
		t.Fatalf("unexpected ActiveCoreMeta: (%q, %q, %d)", coreID, pkgID, gen)
	}
	dst := make([]int16, 256)
	frames, st := eng.ReadAudioCapturePCM(dst, false)
	if st != prshell.AudioCaptureOK || frames != 128 || dst[0] != 1 {
		t.Fatalf("ReadAudioCapturePCM = (frames=%d, st=%v, dst[0]=%d)", frames, st, dst[0])
	}
	if sr := eng.Stop(ctx); !sr.OK {
		t.Fatalf("Stop failed: %+v", sr)
	}
	if _, st := eng.ReadAudioCapturePCM(dst, false); st != prshell.AudioCaptureUnavailable {
		t.Fatalf("expected unavailable after Stop, got %v", st)
	}
}

func TestSaveMediaValidationCallbacksAndErrors(t *testing.T) {
	ctx := context.Background()
	rbf := []byte{0x10, 0x20, 0x30, 0x40}
	insp := testMiSTerInspection(t, rbf)
	shell := &failingBackupShell{backupData: []byte("SRAMDATA")}

	var savedUnit uint8
	var savedBytes []byte
	var saveErr error
	var saveCalls int

	eng, err := New(Config{
		FPGA:           newFakeFPGA(),
		OpenShell:      func(context.Context) (ShellSession, error) { return shell, nil },
		BuildOverlay:   func() ([]byte, error) { return []byte("DTBO"), nil },
		ReadFile:       func(string) ([]byte, error) { return rbf, nil },
		InspectPackage: func(string) (corepackage.Inspection, error) { return insp, nil },
		SkipBoardCheck: true,
		SaveBackup: func(_ context.Context, _, _ string, _ uint64, unit uint8, data []byte) (protocol.MediaUnitStatus, error) {
			saveCalls++
			if saveErr != nil {
				return protocol.MediaUnitStatus{}, saveErr
			}
			savedUnit = unit
			savedBytes = append([]byte(nil), data...)
			return protocol.MediaUnitStatus{
				Unit:  unit,
				State: "ready",
			}, nil
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	// Reject save_media when no core is running.
	if resp := eng.Handle(ctx, Request{Protocol: 2, Operation: "save_media", ExpectedPackageID: insp.PackageID, ExpectedGeneration: 1}); resp.OK {
		t.Fatalf("expected save_media rejected when idle: %+v", resp)
	}

	loadResp := eng.LoadCore(ctx, Request{
		Protocol:    2,
		Operation:   "load_core",
		PackagePath: "/var/lib/fes/pkg",
		PackageID:   insp.PackageID,
	})
	if !loadResp.OK || loadResp.Generation == nil {
		t.Fatalf("LoadCore failed: %+v", loadResp)
	}
	gen := *loadResp.Generation

	// Happy path saves backup and surfaces unit status in Capabilities.MediaUnits.
	saveResp := eng.Handle(ctx, Request{
		Protocol:           2,
		Operation:          "save_media",
		ExpectedPackageID:  insp.PackageID,
		ExpectedGeneration: gen,
		Unit:               2,
	})
	if !saveResp.OK || saveCalls != 1 || savedUnit != 2 || string(savedBytes) != "SRAMDATA" {
		t.Fatalf("save_media mismatch: resp=%+v calls=%d unit=%d data=%q", saveResp, saveCalls, savedUnit, savedBytes)
	}
	if len(saveResp.Capabilities.MediaUnits) != 1 || saveResp.Capabilities.MediaUnits[0].Unit != 2 || saveResp.Capabilities.MediaUnits[0].State != "ready" {
		t.Fatalf("expected MediaUnits updated, got %+v", saveResp.Capabilities.MediaUnits)
	}

	// ReadBackup failure surfaces io_failed in phase "save".
	shell.backupErr = errors.New("boom")
	ioErrResp := eng.Handle(ctx, Request{
		Protocol:           2,
		Operation:          "save_media",
		ExpectedPackageID:  insp.PackageID,
		ExpectedGeneration: gen,
		Unit:               2,
	})
	if ioErrResp.OK || ioErrResp.Error == nil || ioErrResp.Error.Code != "io_failed" || ioErrResp.Error.Phase != "save" {
		t.Fatalf("expected io_failed/save, got %+v", ioErrResp)
	}
	shell.backupErr = nil

	// SaveBackup failure surfaces save_failed in phase "save".
	saveErr = errors.New("disk full")
	svErrResp := eng.Handle(ctx, Request{
		Protocol:           2,
		Operation:          "save_media",
		ExpectedPackageID:  insp.PackageID,
		ExpectedGeneration: gen,
		Unit:               2,
	})
	if svErrResp.OK || svErrResp.Error == nil || svErrResp.Error.Code != "save_failed" || svErrResp.Error.Phase != "save" {
		t.Fatalf("expected save_failed/save, got %+v", svErrResp)
	}

	// Stop clears MediaUnits.
	stopResp := eng.Stop(ctx)
	if !stopResp.OK || len(stopResp.Capabilities.MediaUnits) != 0 {
		t.Fatalf("expected Stop to clear MediaUnits, got %+v", stopResp.Capabilities.MediaUnits)
	}

	// Engine without SaveBackup returns unsupported_interface.
	engNoSave, err := New(Config{
		FPGA:           newFakeFPGA(),
		OpenShell:      func(context.Context) (ShellSession, error) { return &fakeShell{}, nil },
		BuildOverlay:   func() ([]byte, error) { return []byte("DTBO"), nil },
		ReadFile:       func(string) ([]byte, error) { return rbf, nil },
		InspectPackage: func(string) (corepackage.Inspection, error) { return insp, nil },
		SkipBoardCheck: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	lr := engNoSave.LoadCore(ctx, Request{Protocol: 2, Operation: "load_core", PackagePath: "/var/lib/fes/pkg", PackageID: insp.PackageID})
	nsResp := engNoSave.Handle(ctx, Request{Protocol: 2, Operation: "save_media", ExpectedPackageID: insp.PackageID, ExpectedGeneration: *lr.Generation})
	if nsResp.OK || nsResp.Error == nil || nsResp.Error.Code != "unsupported_interface" {
		t.Fatalf("expected unsupported_interface without SaveBackup, got %+v", nsResp)
	}
}
