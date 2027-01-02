// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

package scanout

import (
	"errors"
	"testing"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
	"golang.org/x/sys/unix"
)

func TestUAPIStructLayoutsAndIoctls(t *testing.T) {
	if got := unsafe.Sizeof(PublishRequest{}); got != 24 {
		t.Fatalf("PublishRequest size=%d, want 24", got)
	}
	if got := unsafe.Sizeof(Info{}); got != 104 {
		t.Fatalf("Info size=%d, want 104", got)
	}
	if got := unsafe.Offsetof(Info{}.BuildID); got != 88 {
		t.Fatalf("Info.BuildID offset=%d, want 88", got)
	}
	if got := unsafe.Sizeof(Diagnostics{}); got != 48 {
		t.Fatalf("Diagnostics size=%d, want 48", got)
	}
	if got := unsafe.Sizeof(Retirement{}); got != 96 {
		t.Fatalf("Retirement size=%d, want 96", got)
	}
	if got := unsafe.Sizeof(Mode{}); got != 24 {
		t.Fatalf("Mode size=%d, want 24", got)
	}
	if got := unsafe.Sizeof(EDID{}); got != 272 {
		t.Fatalf("EDID size=%d, want 272", got)
	}
	if got := unsafe.Sizeof(WindowInfo{}); got != 56 {
		t.Fatalf("WindowInfo size=%d, want 56", got)
	}
	if got := unsafe.Offsetof(WindowInfo{}.BuildID); got != 40 {
		t.Fatalf("WindowInfo.BuildID offset=%d, want 40", got)
	}

	// Verify exact Linux _IOC encoding against known values.
	if IoctlInfo != 0x8068d501 {
		t.Fatalf("IoctlInfo=%#x, want 0x8068d501", IoctlInfo)
	}
	if IoctlPublish != 0x4018d502 {
		t.Fatalf("IoctlPublish=%#x, want 0x4018d502", IoctlPublish)
	}
	if IoctlRevoke != 0x0000d503 {
		t.Fatalf("IoctlRevoke=%#x, want 0x0000d503", IoctlRevoke)
	}
	if IoctlPoll != 0xc068d504 {
		t.Fatalf("IoctlPoll=%#x, want 0xc068d504", IoctlPoll)
	}
	if IoctlDiagnostics != 0xc030d505 {
		t.Fatalf("IoctlDiagnostics=%#x, want 0xc030d505", IoctlDiagnostics)
	}
	if IoctlRetirement != 0xc060d506 {
		t.Fatalf("IoctlRetirement=%#x, want 0xc060d506", IoctlRetirement)
	}
	if IoctlMode != 0xc018d507 {
		t.Fatalf("IoctlMode=%#x, want 0xc018d507", IoctlMode)
	}
	if IoctlEDID != 0xc110d508 {
		t.Fatalf("IoctlEDID=%#x, want 0xc110d508", IoctlEDID)
	}
	if IoctlOwnerAlloc != 0x0000d510 || IoctlOwnerReap != 0x0000d511 || IoctlOwnerIdle != 0x0000d512 ||
		IoctlOwnerABI != 0x0000d513 || IoctlOwnerInfo != 0x8068d514 {
		t.Fatalf("owner ioctl mismatch")
	}
	if IoctlOwnerWindowABI != 0x0000d515 || IoctlOwnerWindowAlloc != 0x0000d516 ||
		IoctlOwnerWindowReap != 0x0000d517 || IoctlWindowInfo != 0xc038d520 || IoctlWindowRevoke != 0x0000d521 {
		t.Fatalf("window ioctl mismatch")
	}
}

type fakeOps struct {
	polls     []Info
	stat      StatInfo
	nextFD    int
	idleErr   error
	modeErr   error
	infoErr   error
	reapErr   error
	revokeErr error
	winReap   error
	calls     []uintptr
	closed    []int
	unmapped  int
	mappedBuf []byte
	lastPub   PublishRequest
}

func (f *fakeOps) Open(string, int, uint32) (int, error) {
	f.nextFD++
	return f.nextFD, nil
}
func (f *fakeOps) Fstat(int) (StatInfo, error) { return f.stat, nil }
func (f *fakeOps) Ioctl(_ int, req uintptr, arg unsafe.Pointer) (uintptr, error) {
	f.calls = append(f.calls, req)
	switch req {
	case IoctlOwnerABI:
		return uintptr(ABIVersion), nil
	case IoctlOwnerIdle:
		return 0, f.idleErr
	case IoctlOwnerInfo:
		if f.infoErr != nil {
			return 0, f.infoErr
		}
		info := (*Info)(arg)
		info.Generation = 7
		info.Version = ABIVersion
		return 0, nil
	case IoctlOwnerAlloc:
		f.nextFD++
		return uintptr(f.nextFD), nil
	case IoctlOwnerReap:
		return 0, f.reapErr
	case IoctlOwnerWindowABI:
		return uintptr(WindowVersion), nil
	case IoctlOwnerWindowAlloc:
		f.nextFD++
		return uintptr(f.nextFD), nil
	case IoctlOwnerWindowReap:
		return 0, f.winReap
	case IoctlInfo:
		info := (*Info)(arg)
		info.Generation = 7
		info.Version = ABIVersion
		info.Width = 1280
		info.Height = 720
		return 0, nil
	case IoctlPoll:
		if len(f.polls) > 0 {
			*(*Info)(arg) = f.polls[0]
			f.polls = f.polls[1:]
			return 0, nil
		}
		info := (*Info)(arg)
		info.DisplayedSequence = 9
		return 0, nil
	case IoctlPublish:
		f.lastPub = *(*PublishRequest)(arg)
		return 0, nil
	case IoctlDiagnostics:
		d := (*Diagnostics)(arg)
		d.Flags = DiagnosticsValid
		return 0, nil
	case IoctlRetirement:
		r := (*Retirement)(arg)
		r.Flags = RetirementValid
		return 0, nil
	case IoctlMode:
		if f.modeErr != nil {
			return 0, f.modeErr
		}
		m := (*Mode)(arg)
		m.ActiveHz = m.RefreshHz
		return 0, nil
	case IoctlEDID:
		e := (*EDID)(arg)
		e.Result = EDIDComplete
		e.Data[0] = 0x00
		e.Data[1] = 0xff
		return 0, nil
	case IoctlRevoke:
		return 0, f.revokeErr
	case IoctlWindowInfo:
		w := (*WindowInfo)(arg)
		w.Generation = 11
		w.Span = 4096
		w.State = StateExposed
		return 0, nil
	case IoctlWindowRevoke:
		return 0, nil
	default:
		return 0, unix.ENOTTY
	}
}
func (f *fakeOps) Mmap(_ int, _ int64, length int) ([]byte, error) {
	f.mappedBuf = make([]byte, length)
	return f.mappedBuf, nil
}
func (f *fakeOps) Munmap([]byte) error {
	f.unmapped++
	return nil
}
func (f *fakeOps) Close(fd int) error {
	f.closed = append(f.closed, fd)
	return nil
}

func TestOpenOwnerRejectsNonRootCharDev(t *testing.T) {
	ops := &fakeOps{stat: StatInfo{Mode: unix.S_IFREG | 0o600, Uid: 0, Gid: 0}}
	if _, err := OpenOwnerWithOps(DefaultDevicePath, ops); !errors.Is(err, ErrNotRootCharDevice) {
		t.Fatalf("expected ErrNotRootCharDevice, got %v", err)
	}
	ops.stat = StatInfo{Mode: unix.S_IFCHR | 0o644, Uid: 0, Gid: 0}
	if _, err := OpenOwnerWithOps(DefaultDevicePath, ops); !errors.Is(err, ErrNotRootCharDevice) {
		t.Fatalf("expected ErrNotRootCharDevice for 0644, got %v", err)
	}
}

func TestOwnerGrantAndWindowLifecycle(t *testing.T) {
	ops := &fakeOps{stat: StatInfo{Mode: unix.S_IFCHR | 0o600, Uid: 0, Gid: 0}}
	owner, err := OpenOwnerWithOps("", ops)
	if err != nil {
		t.Fatalf("OpenOwnerWithOps: %v", err)
	}
	// Exercise OpenOwner error path cleanly on a missing/non-device path.
	if _, err := OpenOwner("/nonexistent/fes-de25-scanout"); err == nil {
		t.Fatal("expected error opening nonexistent owner device")
	}

	abi, err := owner.ABI()
	if err != nil || abi != ABIVersion {
		t.Fatalf("ABI()=(%d,%v)", abi, err)
	}
	idle, err := owner.Idle()
	if err != nil || !idle {
		t.Fatalf("Idle()=(%v,%v)", idle, err)
	}
	ops.idleErr = unix.EBUSY
	idle, err = owner.Idle()
	if err != nil || idle {
		t.Fatalf("Idle(EBUSY)=(%v,%v)", idle, err)
	}
	ops.infoErr = unix.ENODATA
	if _, present, err := owner.Info(); err != nil || present {
		t.Fatalf("Info(ENODATA)=(%v,%v)", present, err)
	}
	ops.infoErr = nil
	if info, present, err := owner.Info(); err != nil || !present || info.Generation != 7 {
		t.Fatalf("Info()=(%+v,%v,%v)", info, present, err)
	}

	grant, err := owner.AllocGrant()
	if err != nil {
		t.Fatalf("AllocGrant: %v", err)
	}
	info, err := grant.Info()
	if err != nil || info.Width != 1280 {
		t.Fatalf("grant.Info()=(%+v,%v)", info, err)
	}
	polled, err := grant.Poll(7)
	if err != nil || polled.DisplayedSequence != 9 {
		t.Fatalf("grant.Poll()=(%+v,%v)", polled, err)
	}
	if err := grant.Publish(7, 10, 1); err != nil {
		t.Fatalf("grant.Publish: %v", err)
	}
	if ops.lastPub.Sequence != 10 || ops.lastPub.Slot != 1 || ops.lastPub.Version != ABIVersion {
		t.Fatalf("unexpected publish struct: %+v", ops.lastPub)
	}
	diag, err := grant.Diagnostics(7)
	if err != nil || diag.Flags != DiagnosticsValid {
		t.Fatalf("grant.Diagnostics()=(%+v,%v)", diag, err)
	}
	ret, err := grant.Retirement(7)
	if err != nil || ret.Flags != RetirementValid {
		t.Fatalf("grant.Retirement()=(%+v,%v)", ret, err)
	}
	mode, err := grant.SetRefresh(7, 50)
	if err != nil || mode.ActiveHz != 50 {
		t.Fatalf("grant.SetRefresh()=(%+v,%v)", mode, err)
	}
	edid, err := grant.ReadEDID(7)
	if err != nil || edid.Result != EDIDComplete || edid.Data[1] != 0xff {
		t.Fatalf("grant.ReadEDID()=(result=%d,%v)", edid.Result, err)
	}
	buf, err := grant.Map(4096)
	if err != nil || len(buf) != 4096 {
		t.Fatalf("grant.Map()=(len=%d,%v)", len(buf), err)
	}
	if err := grant.Unmap(); err != nil {
		t.Fatalf("grant.Unmap: %v", err)
	}
	ops.revokeErr = unix.EAGAIN
	done, err := grant.Revoke()
	if err != nil || done {
		t.Fatalf("grant.Revoke(EAGAIN)=(%v,%v)", done, err)
	}
	ops.revokeErr = nil
	done, err = grant.Revoke()
	if err != nil || !done {
		t.Fatalf("grant.Revoke()=(%v,%v)", done, err)
	}
	if err := grant.Close(); err != nil {
		t.Fatalf("grant.Close: %v", err)
	}
	if _, err := grant.Info(); !errors.Is(err, ErrClosed) {
		t.Fatalf("expected ErrClosed after close, got %v", err)
	}

	ops.reapErr = unix.EAGAIN
	if done, err := owner.Reap(); err != nil || done {
		t.Fatalf("owner.Reap(EAGAIN)=(%v,%v)", done, err)
	}
	ops.reapErr = nil
	if done, err := owner.Reap(); err != nil || !done {
		t.Fatalf("owner.Reap()=(%v,%v)", done, err)
	}

	wabi, err := owner.WindowABI()
	if err != nil || wabi != WindowVersion {
		t.Fatalf("owner.WindowABI()=(%d,%v)", wabi, err)
	}
	win, err := owner.AllocWindow()
	if err != nil {
		t.Fatalf("owner.AllocWindow: %v", err)
	}
	if _, err := win.Slice(0, 16); !errors.Is(err, ErrNotMapped) {
		t.Fatalf("expected ErrNotMapped, got %v", err)
	}
	winfo, err := win.Info()
	if err != nil || winfo.Span != 4096 {
		t.Fatalf("win.Info()=(%+v,%v)", winfo, err)
	}
	if err := win.Map(4096); err != nil {
		t.Fatalf("win.Map: %v", err)
	}
	s, err := win.Slice(16, 32)
	if err != nil || len(s) != 32 {
		t.Fatalf("win.Slice()=(len=%d,%v)", len(s), err)
	}
	if _, err := win.Slice(4090, 16); !errors.Is(err, ErrOutOfBounds) {
		t.Fatalf("expected ErrOutOfBounds, got %v", err)
	}
	win.Barrier()
	if err := win.Revoke(); err != nil {
		t.Fatalf("win.Revoke: %v", err)
	}
	if err := win.Close(); err != nil {
		t.Fatalf("win.Close: %v", err)
	}
	ops.winReap = unix.EAGAIN
	if done, err := owner.ReapWindow(); err != nil || done {
		t.Fatalf("owner.ReapWindow(EAGAIN)=(%v,%v)", done, err)
	}
	ops.winReap = nil
	if done, err := owner.ReapWindow(); err != nil || !done {
		t.Fatalf("owner.ReapWindow()=(%v,%v)", done, err)
	}
	if err := owner.Close(); err != nil {
		t.Fatalf("owner.Close: %v", err)
	}
	if err := owner.Close(); err != nil {
		t.Fatalf("second owner.Close: %v", err)
	}
}

type retiringOps struct {
	fakeOps
	drains     int
	idleChecks int
}

func (f *retiringOps) Ioctl(fd int, req uintptr, arg unsafe.Pointer) (uintptr, error) {
	switch req {
	case IoctlOwnerReap:
		f.drains++
		if len(f.closed) != 0 {
			return 0, unix.EBADF
		}
		if f.drains == 1 {
			return 0, unix.EAGAIN
		}
	case IoctlOwnerIdle:
		f.idleChecks++
		if len(f.closed) != 1 || f.unmapped != 1 {
			return 0, unix.EINVAL
		}
		if f.idleChecks == 1 {
			return 0, unix.EBUSY
		}
	}
	return f.fakeOps.Ioctl(fd, req, arg)
}

func TestMenuRetiresOwnerBeforeOverlayRemoval(t *testing.T) {
	ops := &retiringOps{}
	ops.stat = StatInfo{Mode: unix.S_IFCHR | 0o600}
	owner, err := OpenOwnerWithOps("", ops)
	if err != nil {
		t.Fatal(err)
	}
	grant, err := owner.AllocGrant()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = grant.Map(4096); err != nil {
		t.Fatal(err)
	}
	menu := &Menu{owner: owner, grant: grant}
	if err = menu.Close(); err != nil {
		t.Fatal(err)
	}
	if ops.drains != 2 || ops.idleChecks != 2 || len(ops.closed) != 2 {
		t.Fatalf("drains=%d idle checks=%d closed=%v", ops.drains, ops.idleChecks, ops.closed)
	}
}

func TestArcadeFixedRefresh(t *testing.T) {
	ops := &fakeOps{modeErr: unix.EOPNOTSUPP}
	g := &Grant{ops: ops, fd: 7}
	if hz, err := g.arcadeRefresh(1); hz != 60 || err != nil {
		t.Fatalf("fixed raster: %d %v", hz, err)
	}
	ops.modeErr = unix.EIO
	if _, err := g.arcadeRefresh(1); !errors.Is(err, unix.EIO) {
		t.Fatalf("mode error: %v", err)
	}
}

func TestWaitBackSlotAcrossVBlank(t *testing.T) {
	ops := &fakeOps{polls: []Info{{State: StatePending, BackSlot: NoSlot}, {BackSlot: 1}, {State: StateRevoked, BackSlot: NoSlot}}}
	g := &Grant{ops: ops, fd: 7}
	if slot, err := g.waitBackSlot(1); err != nil || slot != 1 {
		t.Fatalf("expected released slot: %v %v", slot, err)
	}
	if _, err := g.waitBackSlot(1); err == nil {
		t.Fatal("revoked slot accepted")
	}
}

func TestDisplayReadbackUsesLatchedSlot(t *testing.T) {
	slots := make([]byte, cpuhdmi.ScanoutSlotCount*cpuhdmi.ScanoutSlotBytes)
	copy(slots[cpuhdmi.ScanoutSlotBytes:], []byte{3, 2, 1, 255})
	info := Info{DisplayedSequence: 12, DisplayedSlot: 1}
	for _, crop := range []bool{false, true} {
		f := copyDisplayed(slots, info, crop)
		// The worker can reuse this slot immediately after the snapshot.
		slots[cpuhdmi.ScanoutSlotBytes] = 0
		rgb := f.rgb24()
		slots[cpuhdmi.ScanoutSlotBytes] = 3
		if f.err != nil || f.seq != 12 || len(rgb) != 1280*720*3 {
			t.Fatal(f.err)
		}
		x := 0
		if crop {
			x = 160
			if rgb[0] != 0 {
				t.Fatal("missing pillarbox")
			}
		}
		if string(rgb[x*3:x*3+3]) != "\x01\x02\x03" {
			t.Fatal("wrong front slot or channel order")
		}
	}
	info.State = StatePending
	if copyDisplayed(slots, info, false).err == nil {
		t.Fatal("pending frame accepted")
	}
}
