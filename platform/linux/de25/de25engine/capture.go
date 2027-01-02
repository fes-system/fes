// SPDX-License-Identifier: GPL-3.0-or-later
package de25engine

import (
	"context"
	"encoding/json"
	"net"
	"os"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
	"github.com/fes-system/fes/sources/software/protocol"
	"golang.org/x/sys/unix"
)

type displayReader interface {
	CaptureDisplay(context.Context) ([]byte, uint32, error)
}

func (e *Engine) captureFrame(ctx context.Context, conn net.Conn, source string) {
	u, ok := conn.(*net.UnixConn)
	e.mu.Lock()
	reader, available := e.arcadeDisplay.(displayReader)
	resp := e.snapshotLocked(nil)
	e.mu.Unlock()
	fail := func(code, msg string) { writeResponse(conn, e.errorResponse(code, msg, "video")) }
	if !ok || !available || resp.ActivePackage == nil || (source != protocol.DisplayFrameSourceDisplay && source != protocol.DisplayFrameSourceAuto) {
		fail("unsupported_interface", "display capture unavailable")
		return
	}
	ctx, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	pixels, seq, err := reader.CaptureDisplay(ctx)
	if err != nil || len(pixels) != cpuhdmi.OutWidth*cpuhdmi.OutHeight*3 || seq == 0 {
		fail("io_failed", "no displayed arcade frame")
		return
	}
	// Never pass the DMA descriptor to an observer.
	fd, err := unix.MemfdCreate("de25-display", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		fail("io_failed", "create display frame")
		return
	}
	file := os.NewFile(uintptr(fd), "de25-display")
	defer file.Close()
	if _, err = file.Write(pixels); err != nil {
		fail("io_failed", "write display frame")
		return
	}
	if _, err = unix.FcntlInt(file.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_SEAL|unix.F_SEAL_SHRINK|unix.F_SEAL_GROW|unix.F_SEAL_WRITE); err != nil {
		fail("io_failed", "seal display frame")
		return
	}
	var now unix.Timespec
	_ = unix.ClockGettime(unix.CLOCK_MONOTONIC, &now)
	reply := struct {
		Response
		Frame struct {
			protocol.DisplayFrameMetadata
			ByteCount int `json:"byte_count"`
		} `json:"frame_capture"`
	}{Response: resp}
	reply.Frame.DisplayFrameMetadata = protocol.DisplayFrameMetadata{Source: protocol.DisplayFrameSourceDisplay, CaptureFormat: "bgrx8888", PixelFormat: protocol.DisplayFramePixelFormatRGB24, Width: cpuhdmi.OutWidth, Height: cpuhdmi.OutHeight, Stride: cpuhdmi.OutWidth * 3, Sequence: seq, MonotonicNS: uint64(now.Nano())}
	reply.Frame.ByteCount = len(pixels)
	data, err := json.Marshal(reply)
	if err != nil {
		fail("io_failed", "encode display frame")
		return
	}
	_ = u.SetWriteDeadline(time.Now().Add(time.Second))
	_, _, _ = u.WriteMsgUnix(append(data, '\n'), unix.UnixRights(fd), nil)
}
