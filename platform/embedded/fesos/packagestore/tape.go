// SPDX-License-Identifier: GPL-3.0-or-later
package packagestore

import (
	"bytes"

	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/de25runtime/mistershell"
	"github.com/fes-system/fes/sources/software/dreamcast"
	"github.com/fes-system/fes/sources/software/protocol"
)

// MaxRetainedTapeBytes is the shared ZX81 unit-0 media size bound. The selected
// tape bytes remain private RAM owned by Selection after storage containment.
const MaxRetainedTapeBytes = 16 << 10

const C64DiskFormat = "c64-d64"
const C64TapeFormat = "c64-tap"

// DreamcastGDIFormat retains only the table. The GD-ROM worker reads adjacent
// tracks from the shared SD lease after reconfiguration.
const DreamcastGDIFormat = "dreamcast-gdi"

const SpectrumTapeFormat = "spectrum-tape"
const MaxRetainedSpectrumTapeBytes = 64 << 10

const SpectrumFullTapeFormat = "spectrum-pzx"
const MaxRetainedSpectrumFullTapeBytes = 16 << 20

const SpectrumSnapshotFormat = "spectrum-sna"
const MaxRetainedSpectrumSnapshotBytes = 256 << 10

const SpectrumDiskFormat = "spectrum-dsk"
const MaxRetainedSpectrumDiskBytes = 1 << 20

const AtariStFloppyFormat = "atari-st-floppy"
const MaxRetainedAtariStFloppyBytes = 3 << 20

const AtariStIpfFormat = "atari-st-ipf"
const MaxRetainedAtariStIpfBytes = 16 << 20

const AtariStZipFormat = "atari-st-zip"
const MaxRetainedAtariStZipBytes = 16 << 20

const PcxtFloppyFormat = "pcxt-floppy"
const MaxRetainedPcxtFloppyBytes = 3 << 20

const PcFloppyFormat = "pc-floppy"
const MaxRetainedPcFloppyBytes = int(cg.FesComputerPcFloppyMaxBytes)

const AtaDiskFormat = "ata-disk"
const MinAtaDiskBytes = int64(cg.FesDe25AtaPagedMinBytes)

// MaxAtaDiskBytes bounds any staged hard disk. Each package's own limit is
// protocol.AtaDiskMaxBytesFor.
const MaxAtaDiskBytes = protocol.AtaDiskLargeMaxBytes

const AtapiCdFormat = "atapi-cd"
const MinAtapiCdBytes = int64(cg.FesComputerAtapiCdMinBytes)
const MaxAtapiCdBytes = int64(cg.FesComputerAtapiCdMaxBytes)

const MisterCartridgeFormat = "mister-cartridge"
const MisterN64Format = "mister-n64"

type TapeRequest struct {
	Path   string `json:"path"`
	Format string `json:"format,omitempty"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

func (r TapeRequest) InputLimit() int {
	switch r.Format {
	case "":
		return MaxRetainedTapeBytes
	case C64TapeFormat:
		return int(cg.FesComputerC64TapeMaxBytes)
	case C64DiskFormat:
		return int(cg.FesComputerC64DiskBytes)
	case DreamcastGDIFormat:
		return dreamcast.MaxGDIBytes
	case SpectrumTapeFormat:
		return MaxRetainedSpectrumTapeBytes
	case SpectrumFullTapeFormat:
		return MaxRetainedSpectrumFullTapeBytes
	case SpectrumSnapshotFormat:
		return MaxRetainedSpectrumSnapshotBytes
	case SpectrumDiskFormat:
		return MaxRetainedSpectrumDiskBytes
	case AtariStFloppyFormat:
		return MaxRetainedAtariStFloppyBytes
	case AtariStIpfFormat:
		return MaxRetainedAtariStIpfBytes
	case AtariStZipFormat:
		return MaxRetainedAtariStZipBytes
	case PcxtFloppyFormat:
		return MaxRetainedPcxtFloppyBytes
	case PcFloppyFormat:
		return MaxRetainedPcFloppyBytes
	case MisterCartridgeFormat:
		return int(protocol.MaxMediaStreamBytes)
	case MisterN64Format:
		return mistershell.N64MaximumBytes
	default:
		return 0
	}
}

func (r TapeRequest) Validate() error {
	if r == (TapeRequest{}) {
		return nil
	}
	if !pathOK(r.Path) || !digest(r.SHA256) {
		return ErrState
	}
	if r.Format == AtaDiskFormat {
		if r.Size < MinAtaDiskBytes || r.Size > MaxAtaDiskBytes || r.Size%int64(cg.FesDe25AtaPagedSectorBytes) != 0 {
			return ErrState
		}
		return nil
	}
	if r.Format == AtapiCdFormat {
		if r.Size < MinAtapiCdBytes || r.Size > MaxAtapiCdBytes {
			return ErrState
		}
		return nil
	}
	limit := r.InputLimit()
	if limit == 0 || r.Size < 1 || r.Size > int64(limit) ||
		(r.Format == C64TapeFormat && !protocol.AdmitC64TapeSize(r.Size)) ||
		(r.Format == C64DiskFormat && r.Size != int64(cg.FesComputerC64DiskBytes)) ||
		(r.Format == PcFloppyFormat && !protocol.AdmitPcFloppySize(r.Size)) {
		return ErrState
	}
	return nil
}

func (p *Selection) Tape() []byte {
	if p == nil {
		return nil
	}
	return bytes.Clone(p.tape)
}

func (p *Selection) TapeFormat() string {
	if p == nil {
		return ""
	}
	return p.tapeFormat
}

func (p *Selection) TapeRequest() TapeRequest {
	if p == nil {
		return TapeRequest{}
	}
	return p.tapeMeta
}

func (p *Selection) Disk() []byte {
	if p == nil {
		return nil
	}
	return bytes.Clone(p.disk)
}

func (p *Selection) DiskFormat() string {
	if p == nil {
		return ""
	}
	return p.diskFormat
}

func (p *Selection) DiskRequest() TapeRequest {
	if p == nil {
		return TapeRequest{}
	}
	return p.diskMeta
}
