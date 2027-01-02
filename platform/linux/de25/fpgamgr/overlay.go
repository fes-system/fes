// SPDX-License-Identifier: GPL-3.0-or-later

package fpgamgr

import (
	"encoding/binary"
	"errors"
	"fmt"
)

// OverlayProfile selects the configfs DTBO layout constructed by BuildOverlay.
// Values mirror De25OverlayProfile in native/linux/de25_fpga_manager.hpp.
type OverlayProfile int

const (
	ProfileFirmwareOnly OverlayProfile = iota
	ProfileAllocatedScanout
	ProfileAllocatedScanoutWindow
	ProfileStaticExpansionBase
	ProfileStaticExpansionPersona
	ProfilePersistentHDMIPRBase
)

const (
	// DefaultFirmwareName is the staged RBF filename referenced by full overlays.
	DefaultFirmwareName = "fes-go-runtime-core.rbf"
	// DefaultPersonaFirmwareName is the staged RBF filename referenced by persona overlays.
	DefaultPersonaFirmwareName = "fes-runtime-persona.rbf"

	fdtMagic          uint32 = 0xd00dfeed
	fdtVersion        uint32 = 17
	fdtLastCompVer    uint32 = 16
	fdtBeginNode      uint32 = 1
	fdtEndNode        uint32 = 2
	fdtProp           uint32 = 3
	fdtEnd            uint32 = 9
	fdtReserveMapOff  uint32 = 40
	fdtStructStart    uint32 = 56
	configTimeoutUSec uint32 = 30_000_000
)

// ErrInvalidProfile indicates an unrecognized OverlayProfile value.
var ErrInvalidProfile = errors.New("fpgamgr: invalid overlay profile")

func appendBE32(buf []byte, v uint32) []byte {
	var b [4]byte
	binary.BigEndian.PutUint32(b[:], v)
	return append(buf, b[:]...)
}

func pad4(buf []byte) []byte {
	for len(buf)&3 != 0 {
		buf = append(buf, 0)
	}
	return buf
}

func appendNode(buf []byte, name string) []byte {
	buf = appendBE32(buf, fdtBeginNode)
	buf = append(buf, name...)
	buf = append(buf, 0)
	return pad4(buf)
}

func appendStringProp(buf []byte, nameOff uint32, val string) []byte {
	buf = appendBE32(buf, fdtProp)
	buf = appendBE32(buf, uint32(len(val)+1))
	buf = appendBE32(buf, nameOff)
	buf = append(buf, val...)
	buf = append(buf, 0)
	return pad4(buf)
}

// BuildOverlay encodes an FDT v17 device-tree overlay matching
// De25ProgrammingOverlay in sources/libmister-runtime/src/native/linux/de25_fpga_manager.cpp.
func BuildOverlay(profile OverlayProfile) ([]byte, error) {
	switch profile {
	case ProfileFirmwareOnly,
		ProfileAllocatedScanout,
		ProfileAllocatedScanoutWindow,
		ProfileStaticExpansionBase,
		ProfileStaticExpansionPersona,
		ProfilePersistentHDMIPRBase:
	default:
		return nil, fmt.Errorf("%w: %d", ErrInvalidProfile, profile)
	}

	const (
		namesBase      = "target-path\x00firmware-name\x00config-complete-timeout-us\x00"
		compatibleStr  = "compatible\x00"
		partialStr     = "partial-fpga-config\x00"
		targetOff      = uint32(0)
		firmwareOff    = uint32(12)
		timeoutOff     = uint32(26)
		extraStringOff = uint32(len(namesBase))
	)

	window := profile == ProfileAllocatedScanoutWindow
	scanout := profile == ProfileAllocatedScanout || window
	staticBase := profile == ProfileStaticExpansionBase
	persistentBase := profile == ProfilePersistentHDMIPRBase
	base := staticBase || persistentBase
	persona := profile == ProfileStaticExpansionPersona

	targetPath := "/fpga-region"
	firmwareName := DefaultFirmwareName
	if persona {
		targetPath = "/fpga-region/fes-expansion"
		firmwareName = DefaultPersonaFirmwareName
	}

	var tree []byte
	tree = appendNode(tree, "")
	tree = appendNode(tree, "fragment@0")
	tree = appendStringProp(tree, targetOff, targetPath)
	tree = appendNode(tree, "__overlay__")
	tree = appendStringProp(tree, firmwareOff, firmwareName)
	tree = appendBE32(tree, fdtProp)
	tree = appendBE32(tree, 4)
	tree = appendBE32(tree, timeoutOff)
	tree = appendBE32(tree, configTimeoutUSec)
	if persona {
		tree = appendBE32(tree, fdtProp)
		tree = appendBE32(tree, 0)
		tree = appendBE32(tree, extraStringOff)
	}
	if scanout || base {
		compat := "fes,de25-linux-dma-scanout"
		if staticBase {
			compat = "fes,de25-linux-static-expansion"
		} else if persistentBase {
			compat = "fes,de25-linux-hdmi-pr-shell"
		}
		tree = appendNode(tree, "scanout")
		tree = appendStringProp(tree, extraStringOff, compat)
		tree = appendBE32(tree, fdtEndNode)
	}
	if window {
		tree = appendNode(tree, "window")
		tree = appendStringProp(tree, extraStringOff, "fes,de25-linux-dma-window")
		tree = appendBE32(tree, fdtEndNode)
	}
	if base {
		tree = appendNode(tree, "fes-expansion")
		tree = appendStringProp(tree, extraStringOff, "fpga-region")
		tree = appendBE32(tree, fdtEndNode)
	}
	tree = appendBE32(tree, fdtEndNode)
	tree = appendBE32(tree, fdtEndNode)
	tree = appendBE32(tree, fdtEndNode)
	tree = appendBE32(tree, fdtEnd)

	stringsBuf := []byte(namesBase)
	if scanout || base {
		stringsBuf = append(stringsBuf, compatibleStr...)
	}
	if persona {
		stringsBuf = append(stringsBuf, partialStr...)
	}

	totalSize := fdtStructStart + uint32(len(tree)) + uint32(len(stringsBuf))
	blob := make([]byte, 0, totalSize)
	for _, word := range []uint32{
		fdtMagic,
		totalSize,
		fdtStructStart,
		fdtStructStart + uint32(len(tree)),
		fdtReserveMapOff,
		fdtVersion,
		fdtLastCompVer,
		0,
		uint32(len(stringsBuf)),
		uint32(len(tree)),
	} {
		blob = appendBE32(blob, word)
	}
	// Empty 64-bit memory reservation map terminator fills bytes [40..56).
	blob = append(blob, make([]byte, fdtStructStart-uint32(len(blob)))...)
	blob = append(blob, tree...)
	blob = append(blob, stringsBuf...)
	return blob, nil
}
