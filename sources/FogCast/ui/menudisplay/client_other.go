//go:build !linux

package menudisplay

import (
	"context"
	"errors"
)

const (
	Width      = 1280
	Height     = 720
	Stride     = Width * 4
	FrameBytes = Stride * Height
	SlotBytes  = 4 << 20
	Slots      = 2
	Format     = "bgrx8888"
)

type Client struct{ Path string }
type Status struct {
	Available                                   bool
	FrameMapping                                bool
	Session                                     bool
	Focus                                       string
	Error                                       *MenuError
	PackageID                                   string
	CoreGeneration                              uint64
	Generation                                  uint64
	Width, Height, Stride, ByteCount, SlotBytes int
	Slots                                       int
	Format                                      string
	DisplayedSequence, Underflows               uint64
	Picture                                     []int
	Paused                                      string
	Live                                        *Live
}

type MenuError struct{ Code, Message, Phase string }
type StartupStatus struct {
	State, PackageID string
	Generation       uint64
	Plane            *Status
	RuntimePID       int
	RuntimeStart     string
}

// The runtime's verdicts on whether scanout is showing the frame it has
// committed. Only ScanoutFrameMismatched is a loss.
const (
	ScanoutFrameUnknown    = "unknown"
	ScanoutFrameMatching   = "matching"
	ScanoutFrameMismatched = "mismatched"
)

// Live is what the runtime last measured on the display registers and the
// HDMI transmitter themselves. It is absent when nothing was measured.
type Live struct {
	Enabled, Faulted, Quiesced         bool
	DisplayedSequence, UnderflowsTotal uint64
	// ScanoutFrame is the runtime's verdict on whether scanout shows the
	// committed frame. DisplayedSequence beside it is a sample, not something
	// to compare with this client's own present. Empty from a runtime that
	// publishes no verdict.
	ScanoutFrame string
	// RecoveryAbandoned says the runtime has stopped trying to recover this
	// loss. Older runtimes never send it.
	RecoveryAbandoned bool
	Transmitter       *Transmitter
}

// Transmitter is one set of ADV7513 reads taken by the same health check.
type Transmitter struct {
	HotPlug, RxSense, PLLLock bool
	VIC                       int
}
type Result struct {
	Generation, DisplayedSequence, Underflows uint64
	Timing                                    Timing
}

func New(path string) *Client { return &Client{Path: path} }
func (*Client) StartupStatus(context.Context) (StartupStatus, error) {
	return StartupStatus{}, errors.New("native menu requires Linux")
}
func (*Client) Status(context.Context) (Status, error) {
	return Status{}, errors.New("native menu requires Linux")
}
func (*Client) Present(context.Context, uint64, []byte) (Result, error) {
	return Result{}, errors.New("native menu requires Linux")
}
func (*Client) PresentDamage(context.Context, uint64, []byte, Damage) (Result, error) {
	return Result{}, errors.New("native menu requires Linux")
}
func (*Client) Grant(context.Context, uint64) (Grant, error) {
	return Grant{}, errors.New("native menu requires Linux")
}
func (*Client) PresentBlit(context.Context, uint64, BlitFrame) (Result, error) {
	return Result{}, errors.New("native menu requires Linux")
}
func (*Client) Close() error         { return nil }
func (*Client) ReleaseWindow() error { return nil }
func (*Client) PlayMenuAudio(context.Context, []int16) error {
	return errors.New("native menu requires Linux")
}
func (*Client) DisplayEDID(context.Context) ([]byte, error) {
	return nil, errors.New("native menu requires Linux")
}
func (*Client) SetDisplayRefresh(context.Context, int) error {
	return errors.New("native menu requires Linux")
}
