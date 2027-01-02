// SPDX-License-Identifier: GPL-3.0-or-later
package de25engine

import (
	"bufio"
	"context"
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
	id := e.cfg.MenuID
	menu := &MenuDisplay{Available: true, PackageID: &id, Generation: e.displayEpoch,
		Width: cpuhdmi.OutWidth, Height: cpuhdmi.OutHeight, Stride: cpuhdmi.OutWidth * 4, ByteCount: frameBytes, SlotBytes: slotBytes, Slots: 2, Format: "bgrx8888", DisplayedSequence: e.frames.sequence}
	if e.idleDisplay != nil {
		info, err := e.idleDisplay.ScanoutState()
		if err != nil {
			menu.Available = false
			menu.Error = &ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "overlay"}
			return menu
		}
		menu.DisplayedSequence = uint64(info.DisplayedSequence)
		menu.Underflows = uint64(info.Underflows)
		menu.Live = &MenuDisplayLive{Enabled: info.HardwareStatus&2 != 0, Faulted: info.HardwareStatus&0x30 != 0 || info.HardwareErrors != 0, DisplayedSequence: menu.DisplayedSequence, UnderflowsTotal: menu.Underflows, ScanoutFrame: "unknown"}
		if uint64(info.DisplayedSlot) < menu.Slots && info.DisplayedSequence != 0 && info.DisplayedSequence == info.AcceptedSequence && menu.Live.Enabled && !menu.Live.Faulted {
			menu.Live.ScanoutFrame = "matching"
		}

		return menu
	}
	if e.activePackage != nil {
		id = e.activePackage.PackageID
	}
	r := e.arcadeDisplay.Picture()
	menu.Session = true
	menu.Available = e.frames.visible
	menu.Focus = e.frames.focus
	menu.CoreGeneration = e.generation
	if !r.Empty() {
		menu.Picture = []int{r.Min.X, r.Min.Y, r.Dx(), r.Dy()}
	}
	return menu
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
	resp.MenuFrame = &menuFrame{Generation: e.displayEpoch, Format: "bgrx8888", Slots: 2, SlotBytes: slotBytes}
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
	if !ok || e.arcadeDisplay == nil || req.ExpectedGeneration != e.displayEpoch || e.frames.busy {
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
	resp.MenuFrame = &menuFrame{Generation: e.displayEpoch, Slot: &slot, Preparation: e.frames.preparation}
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
	if err != nil || prefix || len(line) >= MaxLineBytes || json.Unmarshal(line, &commit) != nil || commit.Protocol != ProtocolVersion || commit.Operation != "menu_frame_commit" || commit.Generation != e.displayEpoch || file != e.frames.file || commit.Slot == nil || *commit.Slot != slot {
		writeResponse(conn, e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "invalid overlay commit", Phase: "overlay"}))
		return
	}
	pixels := make([]byte, frameBytes)
	if _, err = file.ReadAt(pixels, int64(slot*slotBytes)); err != nil {
		writeResponse(conn, e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "overlay"}))
		return
	}
	if e.frames.visible {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		err = e.arcadeDisplay.Submit(ctx, pixels)
		cancel()
		if err != nil {
			writeResponse(conn, e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "overlay"}))
			return
		}
	}
	e.frames.sequence++
	resp = e.snapshotLocked(nil)
	seq := resp.MenuDisplay.DisplayedSequence
	resp.MenuFrame = &menuFrame{Generation: e.displayEpoch, Slot: &slot, DisplayedSequence: &seq}
	writeResponse(conn, resp)
}

func (e *Engine) sessionDisplay(req Request) Response {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.arcadeDisplay == nil || e.activePackage == nil || req.ExpectedPackageID != e.activePackage.PackageID || req.ExpectedGeneration != e.generation || req.Visible == nil || (req.Focus != "machine" && req.Focus != "launcher") || (!*req.Visible && req.Focus == "launcher") {
		return e.snapshotLocked(&ErrorPayload{Code: "invalid_request", Message: "invalid session display binding, visibility or focus", Phase: "overlay"})
	}
	if req.Focus == "launcher" && e.frames.focus != "launcher" && e.shell != nil {
		ctx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		for port := uint8(0); port < 4; port++ {
			if err := e.shell.SetButtonsForPort(ctx, port, 0); err != nil {
				return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "input"})
			}
			if e.lastAnalog[port] != ([4]int8{}) {
				if err := e.shell.SetAnalog(ctx, port, 0, 0, 0, 0); err != nil {
					return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "input"})
				}
				e.lastAnalog[port] = [4]int8{}
			}
		}
		// Keep sent state until every PS/2 break reaches the shell. The
		// background drain cannot run while this transition holds e.mu.
		e.keyboard.SetDesired([9]uint16{})
		for e.keyboard.Pending() {
			handled, err := e.serviceKeyboardLocked(ctx)
			if err != nil {
				return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "input"})
			}
			if !handled {
				return e.snapshotLocked(&ErrorPayload{Code: "unsupported_interface", Message: "keyboard service unavailable", Phase: "input"})
			}
			if e.keyboard.Pending() {
				select {
				case <-ctx.Done():
					return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: "keyboard release timed out", Phase: "input"})
				case <-time.After(5 * time.Millisecond):
				}
			}
		}
	}
	if !*req.Visible {
		if err := e.arcadeDisplay.Submit(context.Background(), nil); err != nil {
			return e.snapshotLocked(&ErrorPayload{Code: "io_failed", Message: err.Error(), Phase: "overlay"})
		}
	}
	e.frames.focus = req.Focus
	e.frames.visible = *req.Visible
	return e.snapshotLocked(nil)
}
