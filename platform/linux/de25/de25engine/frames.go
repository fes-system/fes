// SPDX-License-Identifier: GPL-3.0-or-later
package de25engine

import (
	"bufio"
	"encoding/json"
	"net"
	"os"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
	"golang.org/x/sys/unix"
)

const frameBytes = cpuhdmi.OutWidth * cpuhdmi.OutHeight * 4
const slotBytes = cpuhdmi.ScanoutSlotBytes

type menuFrame struct {
	Generation        uint64  `json:"generation"`
	Slot              *int    `json:"slot,omitempty"`
	Preparation       uint64  `json:"preparation,omitempty"`
	Format            string  `json:"format,omitempty"`
	Slots             int     `json:"slots,omitempty"`
	SlotBytes         int     `json:"slot_bytes,omitempty"`
	DisplayedSequence *uint64 `json:"displayed_sequence,omitempty"`
	Underflows        uint64  `json:"underflows"`
}

// Only the staging file is shared with the UI. Never grant the client
// access to a DMA buffer which the presenter may be scanning out.
type frameWindow struct {
	focus       string
	visible     bool
	file        *os.File
	preparation uint64
	sequence    uint64
	busy        bool
}

func (f *frameWindow) close() {
	if f.file != nil {
		_ = f.file.Close()
	}
	*f = frameWindow{}
}

func (e *Engine) menuStatusLocked() *MenuDisplay {
	r := e.arcadeDisplay.Picture()
	var id string
	if e.activePackage != nil {
		id = e.activePackage.PackageID
	}
	return &MenuDisplay{Available: true, Session: true, Focus: e.frames.focus, PackageID: &id, CoreGeneration: e.generation, Generation: e.generation,
		Width: cpuhdmi.OutWidth, Height: cpuhdmi.OutHeight, Stride: cpuhdmi.OutWidth * 4, ByteCount: frameBytes, SlotBytes: slotBytes, Slots: 2, Format: "bgrx8888", DisplayedSequence: e.frames.sequence, Picture: []int{r.Min.X, r.Min.Y, r.Dx(), r.Dy()}}
}

func (e *Engine) grantLocked(conn *net.UnixConn, resp Response) {
	fd, err := unix.MemfdCreate("de25-overlay", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		writeResponse(conn, e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "overlay"}))
		return
	}
	file := os.NewFile(uintptr(fd), "de25-overlay")
	if err = file.Truncate(2 * slotBytes); err == nil {
		_, err = unix.FcntlInt(file.Fd(), unix.F_ADD_SEALS, unix.F_SEAL_SHRINK|unix.F_SEAL_GROW|unix.F_SEAL_SEAL)
	}
	if err != nil {
		_ = file.Close()
		writeResponse(conn, e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "overlay"}))
		return
	}
	if e.frames.file != nil {
		_ = e.frames.file.Close()
	}
	e.frames.file = file
	resp.MenuFrame = &menuFrame{Generation: e.generation, Format: "bgrx8888", Slots: 2, SlotBytes: slotBytes}
	data, err := json.Marshal(resp)
	if err == nil {
		_, _, _ = conn.WriteMsgUnix(append(data, '\n'), unix.UnixRights(fd), nil)
	}
}

// A preparation and its commit use the same connection. Do not hold the
// engine lock across client I/O while the user is drawing a frame.
func (e *Engine) handleFrame(conn net.Conn, reader *bufio.Reader, req Request) {
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	e.mu.Lock()
	defer e.mu.Unlock()
	socket, ok := conn.(*net.UnixConn)
	if !ok || e.arcadeDisplay == nil || req.ExpectedGeneration != e.generation || e.frames.busy {
		writeResponse(conn, e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "display unavailable or stale", Phase: "overlay"}))
		return
	}
	resp := e.snapshotLocked(nil)
	if req.Operation == "menu_frame_grant" {
		e.grantLocked(socket, resp)
		return
	}
	file := e.frames.file
	if file == nil {
		writeResponse(conn, e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "no overlay grant", Phase: "overlay"}))
		return
	}
	e.frames.busy = true
	defer func() {
		if e.frames.file == file {
			e.frames.busy = false
		}
	}()
	e.frames.preparation++
	slot := int(e.frames.sequence % 2)
	resp.MenuFrame = &menuFrame{Generation: e.generation, Slot: &slot, Preparation: e.frames.preparation}
	e.mu.Unlock()
	writeResponse(conn, resp)
	line, prefix, err := reader.ReadLine()
	e.mu.Lock()
	var commit struct {
		Protocol   int    `json:"protocol"`
		Operation  string `json:"operation"`
		Generation uint64 `json:"generation"`
		Slot       *int   `json:"slot"`
	}
	if err != nil || prefix || len(line) >= MaxLineBytes || json.Unmarshal(line, &commit) != nil || commit.Protocol != ProtocolVersion || commit.Operation != "menu_frame_commit" || commit.Generation != e.generation || file != e.frames.file || commit.Slot == nil || *commit.Slot != slot {
		writeResponse(conn, e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "invalid overlay commit", Phase: "overlay"}))
		return
	}
	pixels := make([]byte, frameBytes)
	if _, err = file.ReadAt(pixels, int64(slot*slotBytes)); err != nil {
		writeResponse(conn, e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "overlay"}))
		return
	}
	if e.frames.visible {
		e.arcadeDisplay.Present(pixels)
	}
	e.frames.sequence++
	seq := e.frames.sequence
	resp = e.snapshotLocked(nil)
	resp.MenuFrame = &menuFrame{Generation: e.generation, Slot: &slot, DisplayedSequence: &seq}
	writeResponse(conn, resp)
}

func (e *Engine) sessionDisplay(req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.arcadeDisplay == nil || e.activePackage == nil || req.ExpectedPackageID != e.activePackage.PackageID || req.ExpectedGeneration != e.generation || req.Visible == nil || (req.Focus != "machine" && req.Focus != "launcher") || (!*req.Visible && req.Focus == "launcher") {
		return e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "invalid session display binding, visibility or focus", Phase: "overlay"})
	}
	e.frames.focus = req.Focus
	e.frames.visible = *req.Visible
	if !e.frames.visible {
		e.arcadeDisplay.Present(nil)
	}
	return e.snapshotLocked(nil)
}
