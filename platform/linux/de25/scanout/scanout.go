// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

// Package scanout wraps the DE25-Nano /dev/fes-de25-scanout kernel ABI v3 and window v2 UAPI.
package scanout

import (
	"errors"
	"fmt"
	"math"
	"runtime"
	"sync"
	"sync/atomic"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"golang.org/x/sys/unix"
)

var (
	// ErrNotRootCharDevice reports that the owner path is not a root-only 0600 char device.
	ErrNotRootCharDevice = errors.New("scanout: owner device must be root-owned 0600 char device")
	// ErrClosed reports use of a closed Owner, Grant, or WindowGrant.
	ErrClosed = errors.New("scanout: handle is closed")
	// ErrNotMapped reports Slice on an unmapped WindowGrant.
	ErrNotMapped = errors.New("scanout: window grant is not mapped")
	// ErrOutOfBounds reports a slice offset/length outside the mapped grant span.
	ErrOutOfBounds = errors.New("scanout: slice range out of bounds")

	_ hpswindow.Memory = (*WindowGrant)(nil)
)

// StatInfo summarizes the fstat fields checked by OpenOwner.
type StatInfo struct {
	Mode uint32
	Uid  uint32
	Gid  uint32
}

// SysOps abstracts Linux file, ioctl, and mmap operations for unit testing.
type SysOps interface {
	Open(path string, flags int, mode uint32) (int, error)
	Fstat(fd int) (StatInfo, error)
	Ioctl(fd int, req uintptr, arg unsafe.Pointer) (uintptr, error)
	Mmap(fd int, offset int64, length int) ([]byte, error)
	Munmap(data []byte) error
	Close(fd int) error
}

type unixOps struct{}

func (unixOps) Open(path string, flags int, mode uint32) (int, error) {
	return unix.Open(path, flags, mode)
}

func (unixOps) Fstat(fd int) (StatInfo, error) {
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		return StatInfo{}, err
	}
	return StatInfo{Mode: uint32(st.Mode), Uid: st.Uid, Gid: st.Gid}, nil
}

func (unixOps) Ioctl(fd int, req uintptr, arg unsafe.Pointer) (uintptr, error) {
	r1, _, errno := unix.Syscall(unix.SYS_IOCTL, uintptr(fd), req, uintptr(arg))
	if errno != 0 {
		return r1, errno
	}
	return r1, nil
}

func (unixOps) Mmap(fd int, offset int64, length int) ([]byte, error) {
	return unix.Mmap(fd, offset, length, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
}

func (unixOps) Munmap(data []byte) error {
	return unix.Munmap(data)
}

func (unixOps) Close(fd int) error {
	return unix.Close(fd)
}

// Owner holds an open descriptor to /dev/fes-de25-scanout.
type Owner struct {
	mu  sync.Mutex
	fd  int
	ops SysOps
}

// OpenOwner opens path and validates it is a root-owned 0600 character device.
func OpenOwner(path string) (*Owner, error) {
	return OpenOwnerWithOps(path, unixOps{})
}

// OpenOwnerWithOps opens path using ops and validates root-owned 0600 char-device ownership.
func OpenOwnerWithOps(path string, ops SysOps) (*Owner, error) {
	if path == "" {
		path = DefaultDevicePath
	}
	if ops == nil {
		ops = unixOps{}
	}
	fd, err := ops.Open(path, unix.O_RDWR|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, fmt.Errorf("scanout: open owner %s: %w", path, err)
	}
	st, err := ops.Fstat(fd)
	if err != nil {
		_ = ops.Close(fd)
		return nil, fmt.Errorf("scanout: fstat owner %s: %w", path, err)
	}
	if st.Mode&unix.S_IFMT != unix.S_IFCHR || st.Uid != 0 || st.Gid != 0 || st.Mode&0o7777 != 0o600 {
		_ = ops.Close(fd)
		return nil, fmt.Errorf("%w: %s (mode=%#o uid=%d gid=%d)", ErrNotRootCharDevice, path, st.Mode, st.Uid, st.Gid)
	}
	return &Owner{fd: fd, ops: ops}, nil
}

// Close closes the owner descriptor (idempotent).
func (o *Owner) Close() error {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.fd < 0 {
		return nil
	}
	fd := o.fd
	o.fd = -1
	return o.ops.Close(fd)
}

func (o *Owner) checkOpenLocked() error {
	if o.fd < 0 {
		return ErrClosed
	}
	return nil
}

// ABI returns the kernel scanout owner ABI version (expected ABIVersion == 3).
func (o *Owner) ABI() (uint32, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.checkOpenLocked(); err != nil {
		return 0, err
	}
	v, err := o.ops.Ioctl(o.fd, IoctlOwnerABI, nil)
	if err != nil {
		return 0, fmt.Errorf("scanout: owner ABI: %w", err)
	}
	return uint32(v), nil
}

// Idle reports whether no allocation or client reference holds the owner lease.
func (o *Owner) Idle() (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.checkOpenLocked(); err != nil {
		return false, err
	}
	_, err := o.ops.Ioctl(o.fd, IoctlOwnerIdle, nil)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, unix.EBUSY) {
		return false, nil
	}
	return false, fmt.Errorf("scanout: owner idle: %w", err)
}

// Info queries cached active-grant metadata. Returns (zero, false, nil) on ENODATA.
func (o *Owner) Info() (Info, bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.checkOpenLocked(); err != nil {
		return Info{}, false, err
	}
	var info Info
	_, err := o.ops.Ioctl(o.fd, IoctlOwnerInfo, unsafe.Pointer(&info))
	runtime.KeepAlive(&info)
	if errors.Is(err, unix.ENODATA) {
		return Info{}, false, nil
	}
	if err != nil {
		return Info{}, false, fmt.Errorf("scanout: owner info: %w", err)
	}
	return info, true, nil
}

// AllocGrant allocates a new scanout DMA grant FD.
func (o *Owner) AllocGrant() (*Grant, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.checkOpenLocked(); err != nil {
		return nil, err
	}
	fd, err := o.ops.Ioctl(o.fd, IoctlOwnerAlloc, nil)
	if err != nil {
		return nil, fmt.Errorf("scanout: owner alloc: %w", err)
	}
	return &Grant{fd: int(fd), ops: o.ops}, nil
}

// Reap revokes the active scanout grant via kernel hardware proof.
func (o *Owner) Reap() (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.checkOpenLocked(); err != nil {
		return false, err
	}
	_, err := o.ops.Ioctl(o.fd, IoctlOwnerReap, nil)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, unix.EAGAIN) {
		return false, nil
	}
	return false, fmt.Errorf("scanout: owner reap: %w", err)
}

// WindowABI returns the HPS DDR window ABI version (expected WindowVersion == 2).
func (o *Owner) WindowABI() (uint32, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.checkOpenLocked(); err != nil {
		return 0, err
	}
	v, err := o.ops.Ioctl(o.fd, IoctlOwnerWindowABI, nil)
	if err != nil {
		return 0, fmt.Errorf("scanout: owner window ABI: %w", err)
	}
	return uint32(v), nil
}

// AllocWindow allocates an HPS DDR window grant FD.
func (o *Owner) AllocWindow() (*WindowGrant, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.checkOpenLocked(); err != nil {
		return nil, err
	}
	fd, err := o.ops.Ioctl(o.fd, IoctlOwnerWindowAlloc, nil)
	if err != nil {
		return nil, fmt.Errorf("scanout: owner window alloc: %w", err)
	}
	return &WindowGrant{fd: int(fd), ops: o.ops}, nil
}

// ReapWindow reaps the active HPS DDR window grant.
func (o *Owner) ReapWindow() (bool, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if err := o.checkOpenLocked(); err != nil {
		return false, err
	}
	_, err := o.ops.Ioctl(o.fd, IoctlOwnerWindowReap, nil)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, unix.EAGAIN) {
		return false, nil
	}
	return false, fmt.Errorf("scanout: owner window reap: %w", err)
}

// Grant holds a scanout DMA grant FD and optional shared mapping.
type Grant struct {
	mu     sync.Mutex
	fd     int
	ops    SysOps
	mapped []byte
}

func (g *Grant) checkOpenLocked() error {
	if g.fd < 0 {
		return ErrClosed
	}
	return nil
}

// Info queries grant metadata via FES_DE25_DMA_INFO.
func (g *Grant) Info() (Info, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkOpenLocked(); err != nil {
		return Info{}, err
	}
	var info Info
	_, err := g.ops.Ioctl(g.fd, IoctlInfo, unsafe.Pointer(&info))
	runtime.KeepAlive(&info)
	if err != nil {
		return Info{}, fmt.Errorf("scanout: grant info: %w", err)
	}
	return info, nil
}

// Poll refreshes hardware status for generation via FES_DE25_DMA_POLL.
func (g *Grant) Poll(generation uint64) (Info, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkOpenLocked(); err != nil {
		return Info{}, err
	}
	info := Info{Generation: generation, Version: ABIVersion}
	_, err := g.ops.Ioctl(g.fd, IoctlPoll, unsafe.Pointer(&info))
	runtime.KeepAlive(&info)
	if err != nil {
		return Info{}, fmt.Errorf("scanout: grant poll: %w", err)
	}
	return info, nil
}

// Publish submits sequence/slot for generation via FES_DE25_DMA_PUBLISH.
func (g *Grant) Publish(generation uint64, sequence, slot uint32) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkOpenLocked(); err != nil {
		return err
	}
	req := PublishRequest{
		Generation: generation,
		Sequence:   sequence,
		Slot:       slot,
		Version:    ABIVersion,
	}
	_, err := g.ops.Ioctl(g.fd, IoctlPublish, unsafe.Pointer(&req))
	runtime.KeepAlive(&req)
	if err != nil {
		return fmt.Errorf("scanout: grant publish: %w", err)
	}
	return nil
}

// Diagnostics reads cached first-fault diagnostics via FES_DE25_DMA_DIAGNOSTICS.
func (g *Grant) Diagnostics(generation uint64) (Diagnostics, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkOpenLocked(); err != nil {
		return Diagnostics{}, err
	}
	diag := Diagnostics{Generation: generation, Version: DiagnosticsVersion}
	_, err := g.ops.Ioctl(g.fd, IoctlDiagnostics, unsafe.Pointer(&diag))
	runtime.KeepAlive(&diag)
	if err != nil {
		return Diagnostics{}, fmt.Errorf("scanout: grant diagnostics: %w", err)
	}
	return diag, nil
}

// Retirement reads the cached pre-CLEAR retirement receipt via FES_DE25_DMA_RETIREMENT.
func (g *Grant) Retirement(generation uint64) (Retirement, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkOpenLocked(); err != nil {
		return Retirement{}, err
	}
	ret := Retirement{Generation: generation, Version: RetirementVersion}
	_, err := g.ops.Ioctl(g.fd, IoctlRetirement, unsafe.Pointer(&ret))
	runtime.KeepAlive(&ret)
	if err != nil {
		return Retirement{}, fmt.Errorf("scanout: grant retirement: %w", err)
	}
	return ret, nil
}

// SetRefresh updates (or reads when hz==0) the output raster refresh rate via FES_DE25_DMA_MODE.
func (g *Grant) SetRefresh(generation uint64, hz uint32) (Mode, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkOpenLocked(); err != nil {
		return Mode{}, err
	}
	mode := Mode{Generation: generation, Version: ModeVersion, RefreshHz: hz}
	_, err := g.ops.Ioctl(g.fd, IoctlMode, unsafe.Pointer(&mode))
	runtime.KeepAlive(&mode)
	if err != nil {
		return Mode{}, fmt.Errorf("scanout: grant mode: %w", err)
	}
	return mode, nil
}

// ReadEDID fetches the last FPGA-observed display EDID via FES_DE25_DMA_EDID.
func (g *Grant) ReadEDID(generation uint64) (EDID, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkOpenLocked(); err != nil {
		return EDID{}, err
	}
	out := EDID{Generation: generation, Version: EDIDVersion}
	_, err := g.ops.Ioctl(g.fd, IoctlEDID, unsafe.Pointer(&out))
	runtime.KeepAlive(&out)
	if err != nil {
		return EDID{}, fmt.Errorf("scanout: grant edid: %w", err)
	}
	return out, nil
}

// Revoke drains and revokes the grant. Returns (false, nil) on EAGAIN.
func (g *Grant) Revoke() (bool, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkOpenLocked(); err != nil {
		return false, err
	}
	_, err := g.ops.Ioctl(g.fd, IoctlRevoke, nil)
	if err == nil {
		return true, nil
	}
	if errors.Is(err, unix.EAGAIN) {
		return false, nil
	}
	return false, fmt.Errorf("scanout: grant revoke: %w", err)
}

// Map maps length bytes of the scanout grant buffer into the process.
func (g *Grant) Map(length int) ([]byte, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if err := g.checkOpenLocked(); err != nil {
		return nil, err
	}
	if length <= 0 {
		return nil, fmt.Errorf("%w: invalid map length %d", ErrOutOfBounds, length)
	}
	if g.mapped != nil {
		return g.mapped, nil
	}
	data, err := g.ops.Mmap(g.fd, 0, length)
	if err != nil {
		return nil, fmt.Errorf("scanout: mmap grant: %w", err)
	}
	g.mapped = data
	return data, nil
}

// Unmap releases any active mapping on the grant (idempotent).
func (g *Grant) Unmap() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.unmapLocked()
}

func (g *Grant) unmapLocked() error {
	if g.mapped == nil {
		return nil
	}
	data := g.mapped
	g.mapped = nil
	return g.ops.Munmap(data)
}

// Close unmaps (if mapped) and closes the grant descriptor (idempotent).
func (g *Grant) Close() error {
	g.mu.Lock()
	defer g.mu.Unlock()
	unmapErr := g.unmapLocked()
	var closeErr error
	if g.fd >= 0 {
		fd := g.fd
		g.fd = -1
		closeErr = g.ops.Close(fd)
	}
	if unmapErr != nil {
		return unmapErr
	}
	return closeErr
}

// WindowGrant holds an HPS DDR window grant FD and implements hpswindow.Memory.
type WindowGrant struct {
	mu      sync.Mutex
	fd      int
	ops     SysOps
	mapped  []byte
	barrier atomic.Uint64
}

func (w *WindowGrant) checkOpenLocked() error {
	if w.fd < 0 {
		return ErrClosed
	}
	return nil
}

// Info queries window metadata via FES_DE25_DMA_WINDOW_INFO.
func (w *WindowGrant) Info() (WindowInfo, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.checkOpenLocked(); err != nil {
		return WindowInfo{}, err
	}
	info := WindowInfo{Version: WindowVersion}
	_, err := w.ops.Ioctl(w.fd, IoctlWindowInfo, unsafe.Pointer(&info))
	runtime.KeepAlive(&info)
	if err != nil {
		return WindowInfo{}, fmt.Errorf("scanout: window info: %w", err)
	}
	return info, nil
}

// Map maps length bytes of the HPS DDR window grant into the process.
func (w *WindowGrant) Map(length int) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.checkOpenLocked(); err != nil {
		return err
	}
	if length <= 0 {
		return fmt.Errorf("%w: invalid window map length %d", ErrOutOfBounds, length)
	}
	if w.mapped != nil {
		return nil
	}
	data, err := w.ops.Mmap(w.fd, 0, length)
	if err != nil {
		return fmt.Errorf("scanout: mmap window: %w", err)
	}
	w.mapped = data
	return nil
}

// Slice returns a bounded slice view over the mapped window grant.
func (w *WindowGrant) Slice(offset, length uint64) ([]byte, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.mapped == nil {
		return nil, ErrNotMapped
	}
	span := uint64(len(w.mapped))
	if offset > span || length > span-offset || offset > math.MaxInt || length > math.MaxInt {
		return nil, fmt.Errorf("%w: offset=%d length=%d span=%d", ErrOutOfBounds, offset, length, span)
	}
	return w.mapped[offset : offset+length], nil
}

// Barrier emits a full sequentially consistent memory fence.
func (w *WindowGrant) Barrier() {
	w.barrier.Add(1)
}

// Revoke revokes the window grant via FES_DE25_DMA_WINDOW_REVOKE.
func (w *WindowGrant) Revoke() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.checkOpenLocked(); err != nil {
		return err
	}
	_, err := w.ops.Ioctl(w.fd, IoctlWindowRevoke, nil)
	if err != nil {
		return fmt.Errorf("scanout: window revoke: %w", err)
	}
	return nil
}

// Close unmaps (if mapped) and closes the window grant descriptor (idempotent).
func (w *WindowGrant) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	var unmapErr error
	if w.mapped != nil {
		data := w.mapped
		w.mapped = nil
		unmapErr = w.ops.Munmap(data)
	}
	var closeErr error
	if w.fd >= 0 {
		fd := w.fd
		w.fd = -1
		closeErr = w.ops.Close(fd)
	}
	if unmapErr != nil {
		return unmapErr
	}
	return closeErr
}

// Arcade packages declare fes.video.fixed-720p60. A switchable raster
// can override that rate, but the mode register is optional.
func (g *Grant) arcadeRefresh(generation uint64) (uint32, error) {
	mode, err := g.SetRefresh(generation, 0)
	if errors.Is(err, unix.EOPNOTSUPP) {
		return 60, nil
	}
	return mode.ActiveHz, err
}
