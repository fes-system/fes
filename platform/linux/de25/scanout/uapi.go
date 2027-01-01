// SPDX-License-Identifier: GPL-3.0-or-later

package scanout

// UAPI constants mirroring image/kernel/de25-dma/de25_dma.h (ABI v3, window v2).
const (
	DefaultDevicePath = "/dev/fes-de25-scanout"

	ABIVersion         uint32 = 3
	DiagnosticsVersion uint32 = 1
	DiagnosticsValid   uint32 = 1
	RetirementVersion  uint32 = 1
	RetirementValid    uint32 = 1
	ModeVersion        uint32 = 1
	EDIDVersion        uint32 = 1
	WindowVersion      uint32 = 2

	EDIDReading       uint32 = 0
	EDIDComplete      uint32 = 1
	EDIDNone          uint32 = 2
	EDIDNoAcknowledge uint32 = 3
	EDIDBytes                = 256

	StateRevoked   uint32 = 1
	StateExposed   uint32 = 2
	StateUncertain uint32 = 4
	StatePending   uint32 = 8
	NoSlot         uint32 = ^uint32(0)

	iocMagic    = 0xD5
	iocNRBits   = 8
	iocTypeBits = 8
	iocSizeBits = 14
	iocNRShift  = 0
	iocTypShift = iocNRShift + iocNRBits
	iocSizShift = iocTypShift + iocTypeBits
	iocDirShift = iocSizShift + iocSizeBits
	iocNone     = 0
	iocWrite    = 1
	iocRead     = 2
)

func ioc(dir, typ, nr, size uintptr) uintptr {
	return (dir << iocDirShift) | (typ << iocTypShift) | (nr << iocNRShift) | (size << iocSizShift)
}

func iocIO(typ, nr uintptr) uintptr               { return ioc(iocNone, typ, nr, 0) }
func iocIOR(typ, nr, size uintptr) uintptr        { return ioc(iocRead, typ, nr, size) }
func iocIOW(typ, nr, size uintptr) uintptr        { return ioc(iocWrite, typ, nr, size) }
func iocIOWR(typ, nr, size uintptr) uintptr       { return ioc(iocRead|iocWrite, typ, nr, size) }

// Linux ioctl request codes (uintptr so bit-31 _IOR/_IOWR values never overflow int32 on linux/arm).
var (
	IoctlInfo             = iocIOR(iocMagic, 0x01, 104)
	IoctlPublish          = iocIOW(iocMagic, 0x02, 24)
	IoctlRevoke           = iocIO(iocMagic, 0x03)
	IoctlPoll             = iocIOWR(iocMagic, 0x04, 104)
	IoctlDiagnostics      = iocIOWR(iocMagic, 0x05, 48)
	IoctlRetirement       = iocIOWR(iocMagic, 0x06, 96)
	IoctlMode             = iocIOWR(iocMagic, 0x07, 24)
	IoctlEDID             = iocIOWR(iocMagic, 0x08, 272)
	IoctlOwnerAlloc       = iocIO(iocMagic, 0x10)
	IoctlOwnerReap        = iocIO(iocMagic, 0x11)
	IoctlOwnerIdle        = iocIO(iocMagic, 0x12)
	IoctlOwnerABI         = iocIO(iocMagic, 0x13)
	IoctlOwnerInfo        = iocIOR(iocMagic, 0x14, 104)
	IoctlOwnerWindowABI   = iocIO(iocMagic, 0x15)
	IoctlOwnerWindowAlloc = iocIO(iocMagic, 0x16)
	IoctlOwnerWindowReap  = iocIO(iocMagic, 0x17)
	IoctlWindowInfo       = iocIOWR(iocMagic, 0x20, 56)
	IoctlWindowRevoke     = iocIO(iocMagic, 0x21)
)

// PublishRequest mirrors struct fes_de25_dma_publish (24 bytes).
type PublishRequest struct {
	Generation uint64
	Sequence   uint32
	Slot       uint32
	Version    uint32
	Reserved   uint32
}

// Info mirrors struct fes_de25_dma_info (104 bytes).
type Info struct {
	Generation        uint64
	Version           uint32
	AllocationBytes   uint32
	SlotBytes         uint32
	FrameBytes        uint32
	Width             uint32
	Height            uint32
	Stride            uint32
	Slots             uint32
	State             uint32
	Reserved          uint32
	AcceptedSequence  uint32
	DisplayedSequence uint32
	DisplayedSlot     uint32
	PendingSequence   uint32
	PendingSlot       uint32
	BackSlot          uint32
	HardwareStatus    uint32
	HardwareErrors    uint32
	Underflows        uint32
	Outstanding       uint32
	BuildID           [4]uint32
}

// Diagnostics mirrors struct fes_de25_dma_diagnostics (48 bytes).
type Diagnostics struct {
	Generation          uint64
	Version             uint32
	Reserved            uint32
	BuildID             [4]uint32
	Flags               uint32
	FirstFaultState     uint32
	FirstFaultOccupancy uint32
	FirstFaultGaps      uint32
}

// Retirement mirrors struct fes_de25_dma_retirement (96 bytes).
type Retirement struct {
	Generation        uint64
	Version           uint32
	Reserved          uint32
	BuildID           [4]uint32
	Flags             uint32
	AllocationBytes   uint32
	SlotBytes         uint32
	FrameBytes        uint32
	Width             uint32
	Height            uint32
	Stride            uint32
	Slots             uint32
	HardwareStatus    uint32
	HardwareErrors    uint32
	Underflows        uint32
	Outstanding       uint32
	AcceptedSequence  uint32
	DisplayedSequence uint32
	CurrentSequence   uint32
	SlotState         uint32
}

// Mode mirrors struct fes_de25_dma_mode (24 bytes).
type Mode struct {
	Generation uint64
	Version    uint32
	RefreshHz  uint32
	ActiveHz   uint32
	Reserved   uint32
}

// EDID mirrors struct fes_de25_dma_edid (272 bytes).
type EDID struct {
	Generation uint64
	Version    uint32
	Result     uint32
	Data       [EDIDBytes]uint8
}

// WindowInfo mirrors struct fes_de25_dma_window_info (56 bytes).
type WindowInfo struct {
	Generation uint64
	Version    uint32
	Reserved   uint32
	Contract   uint32
	Span       uint32
	Status     uint32
	Fault      uint32
	State      uint32
	Flags      uint32
	BuildID    [4]uint32
}
