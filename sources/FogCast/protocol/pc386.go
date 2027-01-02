package protocol

import (
	"encoding/binary"
	"fmt"
	"net/http"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol/internal/generated"
)

// fes.computer 1.1 contracts the pc386 uses: the ATA hard disk the runtime
// writes into the DDR window, and the per-game fes.pc386.machine record.
const (
	// HardDiskRole is the library media role of a raw ATA hard-disk image.
	HardDiskRole = "hard-disk"
	// AtaDiskUnit is the unit fes.media.ata-disk occupies.
	AtaDiskUnit uint8 = uint8(generated.FesComputerAtaDiskUnit)
	// AtaDiskMinBytes and AtaDiskMaxBytes bound a raw image on DE10, a whole
	// number of AtaDiskSectorBytes sectors. AtaDiskPagedMaxBytes bounds a raw
	// image on DE25 cores that declare fes.fabric.de25-ata-paged 1.0 (2 GiB),
	// and AtaDiskLargeMaxBytes one on cores that also declare
	// fes.fabric.de25-ata-paged-large 1.0 (128 GiB less a sector, all LBA28 has).
	AtaDiskMinBytes      int64 = int64(generated.FesComputerAtaDiskMinBytes)
	AtaDiskMaxBytes      int64 = int64(generated.FesComputerAtaDiskMaxBytes)
	AtaDiskPagedMaxBytes int64 = int64(generated.FesDe25AtaPagedMaxBytes)
	AtaDiskLargeMaxBytes int64 = int64(generated.FesDe25AtaPagedLargeMaxSectors) * AtaDiskSectorBytes
	AtaDiskSectorBytes   int64 = int64(generated.FesComputerAtaDiskSectorBytes)
	// AtaDiskChunkBytes is the dirty-map and delta chunk size.
	AtaDiskChunkBytes uint32 = generated.FesComputerAtaDiskChunkBytes
	// AtaDiskTransport names delivery through the runtime's window writes.
	AtaDiskTransport = "fes-computer-ata-disk-window-v1"
	// AtaDiskPagedTransport names on-demand sector delivery over the DE25 window.
	AtaDiskPagedTransport = "fes-computer-ata-disk-paged-v1"
	// BIOS CMOS 39h translation modes (DE25 paged ATA DiskCommit word 7 bits 1:0).
	AtaDiskTranslationNone  uint8 = uint8(generated.FesDe25AtaPagedTranslationNone)
	AtaDiskTranslationLBA   uint8 = uint8(generated.FesDe25AtaPagedTranslationLba)
	AtaDiskTranslationLarge uint8 = uint8(generated.FesDe25AtaPagedTranslationLarge)
	AtaDiskTranslationRECHS uint8 = uint8(generated.FesDe25AtaPagedTranslationRechs)
	// DiskImageHeader names a staged image by its lowercase SHA-256.
	DiskImageHeader = "X-FogCast-Disk-Image"
	// DiskGeometryHeader carries cylinders/heads/sectors per track, with an
	// optional /lba, /large or /rechs BIOS translation suffix.
	DiskGeometryHeader = "X-FogCast-Disk-Geometry"
	// LibraryGameHeader names the library game that keys per-game core data.
	LibraryGameHeader = "X-FogCast-Library-Game"
	// MachineSettingsHeader carries a pc386 settings update as seven decimals.
	MachineSettingsHeader = "X-FogCast-Machine-Settings"
)

// AtaDiskInterface is the fixed pc386 disk contract.
func AtaDiskInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaAtaDiskID, Major: generated.FesComputerInterfaceMediaAtaDiskMajor, Minor: generated.FesComputerInterfaceMediaAtaDiskMinor}
}

// De25AtaPagedInterface is the DE25 demand-paged ATA transport contract (up to 2 GiB).
func De25AtaPagedInterface() RuntimeContract {
	return RuntimeContract{ID: "fes.fabric.de25-ata-paged", Major: 1, Minor: 0}
}

// De25AtaPagedLargeInterfaceID is the optional interface of a paged ATA disk
// that takes images past 2 GiB.
const De25AtaPagedLargeInterfaceID = "fes.fabric.de25-ata-paged-large"

func PersistenceWordsInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfacePersistenceWordsID, Major: generated.FesComputerInterfacePersistenceWordsMajor, Minor: generated.FesComputerInterfacePersistenceWordsMinor}
}

func Pc386MachineInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfacePc386MachineID, Major: generated.FesComputerInterfacePc386MachineMajor, Minor: generated.FesComputerInterfacePc386MachineMinor}
}

func declaresRequired(descriptor corepackage.Descriptor, want RuntimeContract) bool {
	for _, i := range descriptor.Interfaces {
		if i.Required && i.ID == want.ID && i.Major == int64(want.Major) && i.Minor == int64(want.Minor) {
			return true
		}
	}
	return false
}

// DeclaresAtaDisk reports a fes.computer 1.1 descriptor with the hard disk.
func DeclaresAtaDisk(descriptor corepackage.Descriptor) bool {
	return descriptor.ABI.ID == ComputerABIID && descriptor.ABI.Major == 1 && descriptor.ABI.Minor == 1 &&
		declaresRequired(descriptor, AtaDiskInterface())
}

// DeclaresLaunchDisks reports a package whose hard disk, floppies or CD the kit
// stages before the core starts.
func DeclaresLaunchDisks(descriptor corepackage.Descriptor) bool {
	return DeclaresAtaDisk(descriptor) || DeclaresAtapiCd(descriptor)
}

// DeclaresDe25AtaPaged reports a DE25 pc386 descriptor whose ATA disk is
// served on demand over the 8 KiB shared window region (up to 2 GiB).
func DeclaresDe25AtaPaged(descriptor corepackage.Descriptor) bool {
	return DeclaresAtaDisk(descriptor) && declaresRequired(descriptor, De25AtaPagedInterface())
}

// DeclaresDe25AtaPagedLarge reports a paged ATA disk that takes images past 2 GiB.
func DeclaresDe25AtaPagedLarge(descriptor corepackage.Descriptor) bool {
	return DeclaresDe25AtaPaged(descriptor) && slices.ContainsFunc(descriptor.Interfaces, func(i corepackage.Interface) bool {
		return i.ID == De25AtaPagedLargeInterfaceID && i.Major == 1 && i.Minor == 0
	})
}

// AtaDiskMaxBytesFor returns the hard-disk size ceiling for descriptor:
// 128 MiB on DE10, 2 GiB on DE25 paged ATA, more when it takes large images.
func AtaDiskMaxBytesFor(descriptor corepackage.Descriptor) int64 {
	if DeclaresDe25AtaPagedLarge(descriptor) {
		return AtaDiskLargeMaxBytes
	}
	if DeclaresDe25AtaPaged(descriptor) {
		return AtaDiskPagedMaxBytes
	}
	return AtaDiskMaxBytes
}

// DeclaresPc386Machine reports a fes.computer 1.1 descriptor whose
// persistence words use the fes.pc386.machine layout, keyed per library game.
func DeclaresPc386Machine(descriptor corepackage.Descriptor) bool {
	return descriptor.ABI.ID == ComputerABIID && descriptor.ABI.Major == 1 && descriptor.ABI.Minor == 1 &&
		declaresRequired(descriptor, PersistenceWordsInterface()) && declaresRequired(descriptor, Pc386MachineInterface())
}

// AdmitAtaDiskSizeFor reports a raw image length admitted up to maxBytes.
func AdmitAtaDiskSizeFor(size, maxBytes int64) bool {
	return maxBytes >= AtaDiskMinBytes && maxBytes <= AtaDiskLargeMaxBytes &&
		size >= AtaDiskMinBytes && size <= maxBytes && size%AtaDiskSectorBytes == 0
}

// AdmitHardDiskImportSize reports a raw image length any FogCast hard-disk
// target admits (1 MiB to 128 GiB less a sector, in whole 512-byte sectors).
// Launch admission still enforces each package's exact limit via
// AtaDiskMaxBytesFor.
func AdmitHardDiskImportSize(size int64) bool {
	return AdmitAtaDiskSizeFor(size, AtaDiskLargeMaxBytes)
}

// HardDiskImportSizeMessage says what AdmitHardDiskImportSize takes.
const HardDiskImportSizeMessage = "hard-disk image must be at least 1 MiB and under 128 GiB, in whole 512-byte sectors"

// AtaDiskStatusMaxBytesFor is the limit descriptor's live disk unit reports.
// The core's DiskInfo has 32 bits for it, so a disk that takes large images
// reports the paged limit.
func AtaDiskStatusMaxBytesFor(descriptor corepackage.Descriptor) int64 {
	return min(AtaDiskMaxBytesFor(descriptor), AtaDiskPagedMaxBytes)
}

// ataDiskMaxCylinders is the most cylinders a disk of a target whose limit is
// maxBytes reports. Only large disks go past 16,383, for guests that address
// the whole disk by cylinder, as Kickstart 3.1 does.
func ataDiskMaxCylinders(maxBytes int64) int64 {
	if maxBytes > AtaDiskPagedMaxBytes {
		return int64(generated.FesDe25AtaPagedLargeMaxCylinders)
	}
	return int64(generated.FesComputerAtaDiskMaxCylinders)
}

// DiskGeometry is the physical CHS geometry the disk reports in IDENTIFY
// DEVICE, plus optional BIOS CMOS 39h translation mode (0=none, 1=lba,
// 2=large, 3=rechs; DE25 paged ATA only).
type DiskGeometry struct {
	Cylinders       uint16 `json:"cylinders"`
	Heads           uint16 `json:"heads"`
	SectorsPerTrack uint16 `json:"sectors_per_track"`
	Translation     uint8  `json:"translation,omitempty"`
}

// ValidFor checks the DiskCommit rules for an image of size bytes against a
// target whose hard-disk limit is maxBytes.
func (g DiskGeometry) ValidFor(size, maxBytes int64) bool {
	if g.Translation > AtaDiskTranslationRECHS {
		return false
	}
	if maxBytes <= AtaDiskMaxBytes && g.Translation != AtaDiskTranslationNone {
		return false
	}
	return AdmitAtaDiskSizeFor(size, maxBytes) && g.Cylinders >= 1 && int64(g.Cylinders) <= ataDiskMaxCylinders(maxBytes) &&
		g.Heads >= 1 && uint32(g.Heads) <= generated.FesComputerAtaDiskMaxHeads &&
		g.SectorsPerTrack >= 1 && uint32(g.SectorsPerTrack) <= generated.FesComputerAtaDiskMaxSectorsPerTrack &&
		int64(g.Cylinders)*int64(g.Heads)*int64(g.SectorsPerTrack) <= size/AtaDiskSectorBytes
}

// Valid checks the DE10 DiskCommit rules for an image of size bytes.
func (g DiskGeometry) Valid(size int64) bool {
	return g.ValidFor(size, AtaDiskMaxBytes)
}

func diskTranslationName(t uint8) (string, bool) {
	switch t {
	case AtaDiskTranslationNone:
		return "none", true
	case AtaDiskTranslationLBA:
		return "lba", true
	case AtaDiskTranslationLarge:
		return "large", true
	case AtaDiskTranslationRECHS:
		return "rechs", true
	default:
		return "", false
	}
}

// String is the DiskGeometryHeader form, cylinders/heads/sectors or
// cylinders/heads/sectors/translation when translation is nonzero.
func (g DiskGeometry) String() string {
	if g.Translation == AtaDiskTranslationNone {
		return fmt.Sprintf("%d/%d/%d", g.Cylinders, g.Heads, g.SectorsPerTrack)
	}
	name, ok := diskTranslationName(g.Translation)
	if !ok {
		return fmt.Sprintf("%d/%d/%d/%d", g.Cylinders, g.Heads, g.SectorsPerTrack, g.Translation)
	}
	return fmt.Sprintf("%d/%d/%d/%s", g.Cylinders, g.Heads, g.SectorsPerTrack, name)
}

var diskGeometryRE = regexp.MustCompile(`^([1-9][0-9]{0,4})/([1-9][0-9]?)/([1-9][0-9]?)(?:/(none|lba|large|rechs))?$`)

// ParseDiskGeometry reads the DiskGeometryHeader form; ValidFor still applies.
func ParseDiskGeometry(value string) (DiskGeometry, bool) {
	parts := diskGeometryRE.FindStringSubmatch(value)
	if parts == nil {
		return DiskGeometry{}, false
	}
	var fields [3]uint16
	for i := range fields {
		n, err := strconv.ParseUint(parts[i+1], 10, 16)
		if err != nil {
			return DiskGeometry{}, false
		}
		fields[i] = uint16(n)
	}
	var translation uint8
	switch parts[4] {
	case "", "none":
		translation = AtaDiskTranslationNone
	case "lba":
		translation = AtaDiskTranslationLBA
	case "large":
		translation = AtaDiskTranslationLarge
	case "rechs":
		translation = AtaDiskTranslationRECHS
	default:
		return DiskGeometry{}, false
	}
	return DiskGeometry{Cylinders: fields[0], Heads: fields[1], SectorsPerTrack: fields[2], Translation: translation}, true
}

// bochsLogicalGeometry mirrors Bochs rombios.c's CMOS 39h translation for
// physical (pheads, pspt) and total sectors.
func bochsLogicalGeometry(sectors int64, pheads, pspt uint16, translation uint8) (pcyl, lheads, lspt uint16, clipped, ok bool) {
	c := sectors / (int64(pheads) * int64(pspt))
	if c < 1 {
		return 0, 0, 0, false, false
	}
	if max := int64(generated.FesComputerAtaDiskMaxCylinders); c > max {
		c = max
	}
	pcyl = uint16(c)
	switch translation {
	case AtaDiskTranslationNone:
		return pcyl, pheads, pspt, c > 1024, true
	case AtaDiskTranslationLBA:
		lspt = 63
		h := (sectors / 63) / 1024
		switch {
		case h > 128:
			lheads = 255
		case h > 64:
			lheads = 128
		case h > 32:
			lheads = 64
		case h > 16:
			lheads = 32
		default:
			lheads = 16
		}
		lcyl := sectors / (int64(lheads) * 63)
		return pcyl, lheads, lspt, lcyl > 1024, true
	case AtaDiskTranslationLarge:
		lcyl := int64(pcyl)
		lh := int64(pheads)
		for lcyl > 1024 {
			lcyl >>= 1
			lh <<= 1
			if lh > 255 {
				return 0, 0, 0, false, false
			}
		}
		return pcyl, uint16(lh), pspt, false, true
	case AtaDiskTranslationRECHS:
		if pheads != 16 {
			return 0, 0, 0, false, false
		}
		lcyl := (int64(pcyl) * 16) / 15
		lh := int64(15)
		for lcyl > 1024 {
			lcyl >>= 1
			lh <<= 1
			if lh > 255 {
				return 0, 0, 0, false, false
			}
		}
		return pcyl, uint16(lh), pspt, false, true
	default:
		return 0, 0, 0, false, false
	}
}

// InferDiskGeometry derives the DE10 (1..128 MiB, no BIOS translation) geometry
// an image's partition table was written with.
func InferDiskGeometry(mbr []byte, size int64) (DiskGeometry, error) {
	return InferDiskGeometryFor(mbr, size, AtaDiskMaxBytes)
}

// DiskStartBytes is how much of an image's start InferDiskGeometryFor reads: an
// Amiga's rigid disk block may be in any of the first 16 sectors.
const DiskStartBytes = 16 * AtaDiskSectorBytes

// hasRigidDiskBlock reports an Amiga partition table in the start of an image.
func hasRigidDiskBlock(start []byte) bool {
	for at := 0; at+4 <= len(start) && at < int(DiskStartBytes); at += int(AtaDiskSectorBytes) {
		if string(start[at:at+4]) == "RDSK" {
			return true
		}
	}
	return false
}

// coveringDiskGeometry is the geometry that leaves the fewest sectors past its
// last cylinder, with the largest cylinders of those that are equal.
func coveringDiskGeometry(sectors, maxCylinders int64) DiskGeometry {
	var best DiskGeometry
	var covered int64
	for heads := int64(generated.FesComputerAtaDiskMaxHeads); heads >= 1; heads-- {
		for track := int64(generated.FesComputerAtaDiskMaxSectorsPerTrack); track >= 1; track-- {
			size := heads * track
			cylinders := min(sectors/size, maxCylinders)
			if cylinders*size > covered || cylinders*size == covered && size > int64(best.Heads)*int64(best.SectorsPerTrack) {
				covered = cylinders * size
				best = DiskGeometry{Cylinders: uint16(cylinders), Heads: uint16(heads), SectorsPerTrack: uint16(track)}
			}
		}
	}
	return best
}

// InferDiskGeometryFor derives the physical geometry (and, when maxBytes
// permits DE25 paged ATA above 504 MiB, the BIOS CMOS 39h translation mode)
// an image's partition table was written with. An Amiga's partitions are
// counted in blocks, but Kickstart 3.1's driver reaches them by cylinder, so
// its disk gets a geometry that covers the whole image. mbr is the image's
// first DiskStartBytes; the master boot record alone finds no Amiga disk.
func InferDiskGeometryFor(mbr []byte, size, maxBytes int64) (DiskGeometry, error) {
	if !AdmitAtaDiskSizeFor(size, maxBytes) {
		return DiskGeometry{}, fmt.Errorf("hard-disk image must be 1 to %d MiB in whole 512-byte sectors", maxBytes>>20)
	}
	allowTranslation := maxBytes > AtaDiskMaxBytes
	sectorsTotal := size / AtaDiskSectorBytes
	type chsField struct {
		lba                    uint64
		cylinder, head, sector uint64
	}
	var fields []chsField
	preferred := DiskGeometry{}
	if len(mbr) >= 512 && mbr[510] == 0x55 && mbr[511] == 0xaa {
		for entry := 0; entry < 4; entry++ {
			e := mbr[446+16*entry : 462+16*entry]
			start, count := uint64(binary.LittleEndian.Uint32(e[8:])), uint64(binary.LittleEndian.Uint32(e[12:]))
			if e[4] == 0 || count == 0 {
				continue
			}
			for _, at := range []struct {
				chs []byte
				lba uint64
			}{{e[1:4], start}, {e[5:8], start + count - 1}} {
				if at.chs[1]&0x3f == 0 {
					continue
				}
				fields = append(fields, chsField{lba: at.lba, cylinder: uint64(at.chs[1]&0xc0)<<2 | uint64(at.chs[2]),
					head: uint64(at.chs[0]), sector: uint64(at.chs[1] & 0x3f)})
			}
			if preferred == (DiskGeometry{}) && e[6]&0x3f != 0 {
				preferred = DiskGeometry{Heads: uint16(e[5]) + 1, SectorsPerTrack: uint16(e[6] & 0x3f)}
			}
		}
	}
	if len(fields) == 0 && hasRigidDiskBlock(mbr) {
		return coveringDiskGeometry(sectorsTotal, ataDiskMaxCylinders(maxBytes)), nil
	}
	if len(fields) == 0 {
		heads, sectors := uint16(16), uint16(63)
		cylinders := min(sectorsTotal/int64(heads)/int64(sectors), ataDiskMaxCylinders(maxBytes))
		translation := AtaDiskTranslationNone
		if allowTranslation && cylinders > 1024 {
			// Prefer Bochs LBA when it does not clip cylinders past 1024;
			// otherwise LARGE shifts (e.g. exact 512 MiB and 1 GiB) cleanly
			// preserve full capacity while still using LBA28 on the wire.
			if _, _, _, clipped, ok := bochsLogicalGeometry(sectorsTotal, heads, sectors, AtaDiskTranslationLBA); ok && !clipped {
				translation = AtaDiskTranslationLBA
			} else {
				translation = AtaDiskTranslationLarge
			}
		}
		geometry := DiskGeometry{Cylinders: uint16(cylinders), Heads: heads, SectorsPerTrack: sectors, Translation: translation}
		if !geometry.ValidFor(size, maxBytes) {
			return DiskGeometry{}, fmt.Errorf("hard-disk image is too small for its partition geometry")
		}
		return geometry, nil
	}
	var fits, reportable []DiskGeometry
	fitSet := make(map[[2]uint16]bool)
	for h := uint64(1); h <= 255; h++ {
		for spt := uint64(1); spt <= 63; spt++ {
			fit := true
			for _, f := range fields {
				cylinder := f.lba / (h * spt)
				if cylinder > 1023 {
					fit = f.cylinder == 1023
				} else {
					fit = f.cylinder == cylinder && f.head == f.lba/spt%h && f.sector == f.lba%spt+1
				}
				if !fit {
					break
				}
			}
			if fit {
				g := DiskGeometry{Heads: uint16(h), SectorsPerTrack: uint16(spt)}
				fits = append(fits, g)
				fitSet[[2]uint16{g.Heads, g.SectorsPerTrack}] = true
				if uint32(h) <= generated.FesComputerAtaDiskMaxHeads {
					reportable = append(reportable, g)
				}
			}
		}
	}
	choose := func(candidates []DiskGeometry) (DiskGeometry, bool) {
		if len(candidates) == 1 {
			return candidates[0], true
		}
		for _, g := range candidates {
			if g.Heads == preferred.Heads && g.SectorsPerTrack == preferred.SectorsPerTrack {
				return g, true
			}
		}
		return DiskGeometry{}, false
	}
	if g, ok := choose(reportable); ok {
		cylinders := sectorsTotal / int64(g.Heads) / int64(g.SectorsPerTrack)
		if max := int64(generated.FesComputerAtaDiskMaxCylinders); cylinders > max {
			cylinders = max
		}
		geometry := DiskGeometry{Cylinders: uint16(cylinders), Heads: g.Heads, SectorsPerTrack: g.SectorsPerTrack}
		if !geometry.ValidFor(size, maxBytes) {
			return DiskGeometry{}, fmt.Errorf("hard-disk image is too small for its partition geometry")
		}
		return geometry, nil
	}
	// On DE25 paged ATA, if no <=16-head direct geometry fit, check whether
	// Bochs BIOS LBA, LARGE or RECHS translation of a physical 16/63 (or
	// smaller) geometry produces a matching logical (H, S).
	if allowTranslation && len(fits) > 0 && len(reportable) == 0 {
		tryTranslated := func(pheads, pspt uint16, trans uint8) (DiskGeometry, bool) {
			pcyl, lh, ls, _, ok := bochsLogicalGeometry(sectorsTotal, pheads, pspt, trans)
			if !ok || lh <= uint16(generated.FesComputerAtaDiskMaxHeads) || !fitSet[[2]uint16{lh, ls}] {
				return DiskGeometry{}, false
			}
			g := DiskGeometry{Cylinders: pcyl, Heads: pheads, SectorsPerTrack: pspt, Translation: trans}
			return g, g.ValidFor(size, maxBytes)
		}
		// Prefer LBA on 16/63 when it matches and does not clip, then LARGE
		// on 16/63, then LBA even if clipped, then RECHS on 16/63.
		if g, ok := tryTranslated(16, 63, AtaDiskTranslationLBA); ok {
			if _, _, _, clipped, _ := bochsLogicalGeometry(sectorsTotal, 16, 63, AtaDiskTranslationLBA); !clipped {
				return g, nil
			}
		}
		if g, ok := tryTranslated(16, 63, AtaDiskTranslationLarge); ok {
			return g, nil
		}
		if g, ok := tryTranslated(16, 63, AtaDiskTranslationLBA); ok {
			return g, nil
		}
		if g, ok := tryTranslated(16, 63, AtaDiskTranslationRECHS); ok {
			return g, nil
		}
	}
	switch {
	case len(fits) == 0:
		return DiskGeometry{}, fmt.Errorf("the partition table's CHS fields match no geometry, so set the entry's disk geometry")
	case len(reportable) == 0:
		written := fmt.Sprintf("more than %d heads", generated.FesComputerAtaDiskMaxHeads)
		if g, ok := choose(fits); ok {
			written = fmt.Sprintf("%d heads and %d sectors per track", g.Heads, g.SectorsPerTrack)
		}
		return DiskGeometry{}, fmt.Errorf("the partition table was written for %s, but the disk reports at most %d heads, so set the entry's disk geometry or repartition the image",
			written, generated.FesComputerAtaDiskMaxHeads)
	default:
		return DiskGeometry{}, fmt.Errorf("the partition table fits more than one geometry, so set the entry's disk geometry")
	}
}

// MachineSettings are the settings words 0..7 of the fes.pc386.machine
// record that FogCast writes for the next launch.
type MachineSettings struct {
	Preset      uint16 `json:"preset"`
	Frequency   uint16 `json:"frequency"`
	CodeProfile uint16 `json:"code_profile"`
	Turbo       uint16 `json:"turbo"`
	SBBase      uint16 `json:"sb_base"`
	SBIRQ       uint16 `json:"sb_irq"`
	SBDMA       uint16 `json:"sb_dma"`
	Gameport    uint16 `json:"gameport,omitempty"`
}

// DefaultMachineSettings is a missing record: max, coherent, 220h, IRQ 7, DMA 1, gameport auto.
func DefaultMachineSettings() MachineSettings {
	return MachineSettings{SBBase: uint16(generated.FesComputerPc386SbBase220),
		SBIRQ: uint16(generated.FesComputerPc386SbIrqDefault), SBDMA: uint16(generated.FesComputerPc386SbDma)}
}

// Valid applies the layout's commit rules (mister-packages computer-io.md).
func (m MachineSettings) Valid() bool {
	if uint32(m.Preset) >= generated.FesComputerPc386PresetCount || m.CodeProfile > 1 || m.Turbo > 1 ||
		uint32(m.Gameport) > generated.FesComputerPc386GameportMax {
		return false
	}
	if m.Frequency != 0 && (uint32(m.Preset) == generated.FesComputerPc386PresetMaxPerformance ||
		uint32(m.Frequency) < generated.FesComputerPc386FrequencyMin || uint32(m.Frequency) > generated.FesComputerPc386FrequencyMax) {
		return false
	}
	base := uint32(m.SBBase)
	return (base == generated.FesComputerPc386SbBase220 || base == generated.FesComputerPc386SbBase240) &&
		m.SBIRQ < 16 && generated.FesComputerPc386SbIrqMask&(1<<m.SBIRQ) != 0 && uint32(m.SBDMA) == generated.FesComputerPc386SbDma
}

// String is the MachineSettingsHeader form.
func (m MachineSettings) String() string {
	if m.Gameport != 0 {
		return fmt.Sprintf("%d,%d,%d,%d,%d,%d,%d,%d", m.Preset, m.Frequency, m.CodeProfile, m.Turbo, m.SBBase, m.SBIRQ, m.SBDMA, m.Gameport)
	}
	return fmt.Sprintf("%d,%d,%d,%d,%d,%d,%d", m.Preset, m.Frequency, m.CodeProfile, m.Turbo, m.SBBase, m.SBIRQ, m.SBDMA)
}

// ParseMachineSettings reads the MachineSettingsHeader form; Valid still applies.
func ParseMachineSettings(value string) (MachineSettings, bool) {
	parts := strings.Split(value, ",")
	if len(parts) != 7 && len(parts) != 8 {
		return MachineSettings{}, false
	}
	var fields [8]uint16
	for i, part := range parts {
		if part == "" || len(part) > 5 || (len(part) > 1 && part[0] == '0') {
			return MachineSettings{}, false
		}
		n, err := strconv.ParseUint(part, 10, 16)
		if err != nil {
			return MachineSettings{}, false
		}
		fields[i] = uint16(n)
	}
	return MachineSettings{Preset: fields[0], Frequency: fields[1], CodeProfile: fields[2], Turbo: fields[3],
		SBBase: fields[4], SBIRQ: fields[5], SBDMA: fields[6], Gameport: fields[7]}, true
}

// StagedDisk names a hard-disk image the kit holds by digest, with the
// geometry its library entry launches it with.
type StagedDisk struct {
	SHA256   string       `json:"sha256"`
	Size     int64        `json:"size"`
	Geometry DiskGeometry `json:"geometry"`
}

func (d StagedDisk) ValidFor(maxBytes int64) bool {
	return ValidateDigest(d.SHA256) == nil && d.Geometry.ValidFor(d.Size, maxBytes)
}

func (d StagedDisk) Valid() bool {
	return d.ValidFor(AtaDiskLargeMaxBytes)
}

// LibraryMachineBinding keys the staged disks and any machine settings
// to the same game. A fixed-profile AT uses just the hard disk binding.
type LibraryMachineBinding struct {
	GameID         string
	DreamcastImage string
	Model3Image    string
	NDSCard        *NDSCard
	Disk           *StagedDisk
	Floppies       []StagedFloppy
	CD             *StagedCD
	MidiEnabled    *bool
	SoundFont      *StagedSoundFont
	Serial         *SerialSettings
	Net            *NetSettings
}

func (b LibraryMachineBinding) Valid() bool {
	if b.NDSCard != nil {
		return ValidMediaGameID(b.GameID) && b.NDSCard.Valid() && b.DreamcastImage == "" && b.Model3Image == "" &&
			b.Disk == nil && len(b.Floppies) == 0 && b.CD == nil && b.MidiEnabled == nil && b.SoundFont == nil && b.Serial == nil && b.Net == nil
	}
	if b.DreamcastImage != "" {
		return ValidMediaGameID(b.GameID) && ValidateDigest(b.DreamcastImage) == nil &&
			b.Model3Image == "" && b.Disk == nil && len(b.Floppies) == 0 && b.CD == nil && b.MidiEnabled == nil && b.SoundFont == nil && b.Serial == nil && b.Net == nil
	}
	if b.Model3Image != "" {
		return ValidMediaGameID(b.GameID) && ValidateDigest(b.Model3Image) == nil &&
			b.Disk == nil && len(b.Floppies) == 0 && b.CD == nil && b.MidiEnabled == nil && b.SoundFont == nil && b.Serial == nil && b.Net == nil
	}
	if !ValidMediaGameID(b.GameID) || (b.Disk != nil && !b.Disk.Valid()) || len(b.Floppies) > 2 ||
		(b.CD != nil && !b.CD.Valid()) || (b.SoundFont != nil && !b.SoundFont.Valid()) ||
		(b.SoundFont != nil && b.MidiEnabled != nil && !*b.MidiEnabled) ||
		(b.Serial != nil && !b.Serial.Valid()) ||
		(b.Net != nil && !b.Net.Valid()) {
		return false
	}
	for i, f := range b.Floppies {
		if !f.Valid() || (i == 1 && b.Floppies[0].Unit == f.Unit) {
			return false
		}
	}
	return true
}

// SetHeaders writes the binding onto a library load request. The size is the
// staged file's; the kit reads it, not a header.
func (b LibraryMachineBinding) SetHeaders(h http.Header) {
	h.Set(LibraryGameHeader, b.GameID)
	if b.NDSCard != nil {
		h.Set(NDSCardHeader, b.NDSCard.header())
	}
	if b.DreamcastImage != "" {
		h.Set(DreamcastImageHeader, b.DreamcastImage)
	}
	if b.Model3Image != "" {
		h.Set(Model3ImageHeader, b.Model3Image)
	}
	if b.Disk != nil {
		h.Set(DiskImageHeader, b.Disk.SHA256)
		h.Set(DiskGeometryHeader, b.Disk.Geometry.String())
	}
	for _, f := range b.Floppies {
		h.Add(FloppyImageHeader, f.header())
	}
	if b.CD != nil {
		h.Set(CDImageHeader, b.CD.header())
	}
	if b.MidiEnabled != nil {
		if *b.MidiEnabled {
			h.Set(MidiEnabledHeader, "true")
		} else {
			h.Set(MidiEnabledHeader, "false")
		}
	}
	if b.SoundFont != nil {
		h.Set(SoundFontHeader, b.SoundFont.SHA256)
	}
	setSerialHeaders(h, b.Serial)
	setNetHeaders(h, b.Net)
}

// LibraryMachineHeaders reads an optional binding. It returns nil and true
// when the request carries none; a partial or invalid binding is false.
// Disk.Size, each floppy's Size, CD.Size, and SoundFont.Size are left zero for
// the kit to fill from its staged files.
func LibraryMachineHeaders(h http.Header) (*LibraryMachineBinding, bool) {
	gd := h.Values(DreamcastImageHeader)
	m3 := h.Values(Model3ImageHeader)
	games, images, geometries := h.Values(LibraryGameHeader), h.Values(DiskImageHeader), h.Values(DiskGeometryHeader)
	floppies := h.Values(FloppyImageHeader)
	cds := h.Values(CDImageHeader)
	midiVals := h.Values(MidiEnabledHeader)
	soundFonts := h.Values(SoundFontHeader)
	hasSerial := hasSerialHeaders(h)
	hasNet := hasNetHeaders(h)
	if cards := h.Values(NDSCardHeader); len(cards) != 0 {
		if len(cards) != 1 || len(games) != 1 || len(gd)+len(m3)+len(images)+len(geometries)+len(floppies)+len(cds)+len(midiVals)+len(soundFonts) != 0 || hasSerial || hasNet {
			return nil, false
		}
		card, ok := parseNDSCard(cards[0])
		if !ok || !ValidMediaGameID(games[0]) {
			return nil, false
		}
		return &LibraryMachineBinding{GameID: games[0], NDSCard: card}, true
	}
	if len(gd) > 0 {
		if len(gd) != 1 || len(games) != 1 || len(m3)+len(images)+len(geometries)+len(floppies)+len(cds)+len(midiVals)+len(soundFonts) != 0 || hasSerial || hasNet || gd[0] == "" {
			return nil, false
		}
		b := &LibraryMachineBinding{GameID: games[0], DreamcastImage: gd[0]}
		if !b.Valid() {
			return nil, false
		}
		return b, true
	}
	if len(m3) > 0 {
		if len(m3) != 1 || len(games) != 1 || len(images)+len(geometries)+len(floppies)+len(cds)+len(midiVals)+len(soundFonts) != 0 || hasSerial || hasNet || m3[0] == "" {
			return nil, false
		}
		b := &LibraryMachineBinding{GameID: games[0], Model3Image: m3[0]}
		if !b.Valid() {
			return nil, false
		}
		return b, true
	}
	if len(games) == 0 && len(images) == 0 && len(geometries) == 0 && len(floppies) == 0 && len(cds) == 0 && len(midiVals) == 0 && len(soundFonts) == 0 && !hasSerial && !hasNet {
		return nil, true
	}
	if len(floppies) > 2 || len(cds) > 1 || len(soundFonts) > 1 {
		return nil, false
	}
	midiEnabled, midiOK := parseMidiEnabledHeader(h)
	if !midiOK {
		return nil, false
	}
	serial, serialOK := parseSerialHeaders(h)
	if !serialOK {
		return nil, false
	}
	netCfg, netOK := parseNetHeaders(h)
	if !netOK {
		return nil, false
	}
	if len(games) != 1 || !ValidMediaGameID(games[0]) || len(images) != len(geometries) || len(images) > 1 {
		return nil, false
	}
	binding := &LibraryMachineBinding{GameID: games[0], MidiEnabled: midiEnabled, Serial: serial, Net: netCfg}
	if len(images) == 1 {
		geometry, ok := ParseDiskGeometry(geometries[0])
		if !ok || ValidateDigest(images[0]) != nil {
			return nil, false
		}
		binding.Disk = &StagedDisk{SHA256: images[0], Geometry: geometry}
	}
	for i, value := range floppies {
		floppy, ok := parseFloppyHeader(value)
		if !ok || (i == 1 && binding.Floppies[0].Unit == floppy.Unit) {
			return nil, false
		}
		binding.Floppies = append(binding.Floppies, floppy)
	}
	if len(cds) == 1 {
		cd, ok := parseCDHeader(cds[0])
		if !ok {
			return nil, false
		}
		binding.CD = &cd
	}
	if len(soundFonts) == 1 {
		if ValidateDigest(soundFonts[0]) != nil || (midiEnabled != nil && !*midiEnabled) {
			return nil, false
		}
		binding.SoundFont = &StagedSoundFont{SHA256: soundFonts[0]}
	}
	return binding, true
}

// HardDiskRequestError refuses a hard-disk image or geometry the disk cannot hold.
// Kit messages the host shows as they are. StagedDiskCorruptMessage follows a
// launch whose staged image no longer matched its digest; the kit removed it,
// so the next launch stages it again. DiskImageStorageFullMessage is an
// upload that ran the SD card out of space.
const (
	StagedDiskCorruptMessage    = "the staged hard-disk image was corrupt and has been removed; launch again to stage it again"
	StagedFloppyCorruptMessage  = "the staged floppy image was corrupt and has been removed; launch again to stage it again"
	DiskImageStorageFullMessage = "the kit's SD card has no room for this hard-disk image"
)

func HardDiskRequestErrorFor(maxBytes int64) *APIError {
	return &APIError{Code: CodeBadRequest, Phase: "request",
		Message: fmt.Sprintf("hard-disk media requires a raw image of 1 to %d MiB in whole 512-byte sectors, with at most %d cylinders, 16 heads and 63 sectors per track inside it", (maxBytes+AtaDiskSectorBytes)>>20, ataDiskMaxCylinders(maxBytes))}
}

func HardDiskRequestError() *APIError {
	return HardDiskRequestErrorFor(AtaDiskMaxBytes)
}

// DiskImageStatus reports one image the kit holds for hard-disk launches.
type DiskImageStatus struct {
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
	Staged bool   `json:"staged"`
}
