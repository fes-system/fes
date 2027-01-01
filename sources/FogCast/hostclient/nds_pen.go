// SPDX-License-Identifier: GPL-3.0-or-later
package hostclient

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"image"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/fes-system/fes/sources/software/internal/hidkeys"
	"github.com/fes-system/fes/sources/software/remoteinput"
)

var (
	ErrNDSPenSession = errors.New("launcher did not confirm the DS input session")
	ErrNDSPenReceipt = errors.New("DS input was not confirmed")
)

// The presenter is stacked on the physical 1280x720 canvas. Use the first
// texel that the runtime's inverse (floor) map resolves to this LCD pixel.
func ndsPen(p image.Point, down bool) remoteinput.Event {
	e := remoteinput.Event{Device: remoteinput.DeviceNDSTouch, Kind: remoteinput.KindNDSTouch, Action: remoteinput.ActionAbsolute}
	if down {
		x := 400 + (p.X*480+255)/256
		y := 360 + (p.Y*360+191)/192
		e.Code, e.Value = 1, int32(x|y<<16)
	}
	return e
}

// NDSInput serializes reports from buttons and the pen on the same
// authenticated source. Use it only within RunNDSInput's callback.
type NDSInput struct {
	ctx   context.Context
	write func(remoteinput.Event) error
	ping  func() error
	down  bool
	err   error
}

func (in *NDSInput) send(e remoteinput.Event) error {
	if in.err != nil {
		return in.err
	}
	if err := in.ctx.Err(); err != nil {
		return err
	}
	in.err = in.write(e)
	return in.err
}

func (in *NDSInput) Touch(p image.Point) error {
	if !p.In(image.Rect(0, 0, 256, 192)) {
		return ErrNDSPenSession
	}
	if err := in.send(ndsPen(p, true)); err != nil {
		return err
	}
	in.down = true
	return nil
}

func (in *NDSInput) Lift() error {
	if !in.down || in.err != nil {
		return in.err
	}
	// A healthy stream can still confirm a final lift after cancellation.
	in.down = false
	in.err = in.write(ndsPen(image.Point{}, false))
	return in.err
}

// Button takes a merged DS control after the launcher has accounted for
// all physical contributors. The computer's pad has only eight bits.
// The board reads X, Y, L and R from HID usages A, S, Q and W.
// The two stick clicks drive the lid and microphone keys.
func (in *NDSInput) Button(e remoteinput.Event, keyboardHID bool) error {
	if e.Device != remoteinput.DeviceGamepad || e.Kind != remoteinput.KindButton || e.Player != 0 ||
		(e.Action != remoteinput.ActionPress && e.Action != remoteinput.ActionRelease) || e.Value != 0 {
		return ErrNDSPenSession
	}
	var usage uint8
	switch e.Code {
	case remoteinput.ButtonA, remoteinput.ButtonB, remoteinput.ButtonSelect, remoteinput.ButtonStart,
		remoteinput.ButtonDPadUp, remoteinput.ButtonDPadDown, remoteinput.ButtonDPadLeft, remoteinput.ButtonDPadRight:
		return in.send(e)
	case remoteinput.ButtonX: // the left button, the DS's Y
		usage = 22
	case remoteinput.ButtonY: // the top button, the DS's X
		usage = 4
	case remoteinput.ButtonL:
		usage = 20
	case remoteinput.ButtonR:
		usage = 26
	case remoteinput.ButtonL3:
		usage = 15 // L closes the lid
	case remoteinput.ButtonR3:
		usage = 16 // M simulates blowing
	default:
		return ErrNDSPenSession
	}
	key, ok := hidkeys.Event(usage, e.Action == remoteinput.ActionPress)
	if !keyboardHID || !ok {
		return ErrNDSPenSession
	}
	return in.send(key)
}

// KeepAlive sends an empty packet. It carries no guest input or sequence.
func (in *NDSInput) KeepAlive() error {
	if in.err != nil {
		return in.err
	}
	if err := in.ctx.Err(); err != nil {
		return err
	}
	if in.ping() != nil {
		in.err = ErrNDSPenReceipt
	}
	return in.err
}

// RunNDSInput claims one paired launcher source. open posts using the
// target and credentials that supplied id. After a lost receipt we close
// without replay. The bridge releases held buttons on disconnect.
func RunNDSInput(ctx context.Context, id string,
	open func(context.Context, string, io.Reader) (*http.Response, error),
	drive func(*NDSInput) error) error {
	session, err := strconv.ParseUint(id, 16, 64)
	if err != nil || session == 0 || strconv.FormatUint(session, 16) != id {
		return ErrNDSPenSession
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// Allow a short explicit lift on cancellation. Close on
	// uncertainty so the original source releases, with no retry or reconnect.
	stream, cancel := context.WithCancel(context.WithoutCancel(ctx))
	defer cancel()
	stop := context.AfterFunc(ctx, func() { time.AfterFunc(300*time.Millisecond, cancel) })
	defer stop()
	reader, writer := io.Pipe()
	defer writer.Close()
	unblock := context.AfterFunc(stream, func() { reader.Close() })
	defer unblock()
	resp, err := open(stream, "/api/v1/launcher/input?receipts=1&session_id="+id, reader)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	lines := bufio.NewReaderSize(resp.Body, 4096)
	read := func(value any) bool {
		line, err := lines.ReadSlice('\n')
		return err == nil && json.Unmarshal(line, value) == nil
	}
	var ready struct {
		Ready, Receipts bool
		SessionID       string `json:"session_id"`
	}
	if !read(&ready) || !ready.Ready || !ready.Receipts || ready.SessionID != id {
		return ErrNDSPenSession
	}
	encode := json.NewEncoder(writer)
	sequence := 0
	send := func(e remoteinput.Event) error {
		sequence++
		var ack struct {
			Sequence int
			Status   string
		}
		if encode.Encode(struct {
			Sequence int               `json:"sequence"`
			Event    remoteinput.Event `json:"event"`
		}{sequence, e}) != nil || !read(&ack) || ack.Sequence != sequence || ack.Status != "accepted" {
			return ErrNDSPenReceipt
		}
		return nil
	}
	in := &NDSInput{ctx: ctx, write: send, ping: func() error { return encode.Encode(struct{}{}) }}
	driveErr := drive(in)
	if err := in.Lift(); err != nil {
		return err
	}
	// Finish the request and let the host release ownership before returning.
	writer.Close()
	if _, err := lines.ReadByte(); err != io.EOF {
		return ErrNDSPenReceipt
	}
	if driveErr != nil {
		return driveErr
	}
	return ctx.Err()
}
