package protocol

import (
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol/internal/generated"
)

// MediaSlot identifies one declared media slot on a core package by its
// runtime media unit and library role.
type MediaSlot struct {
	Unit uint8  `json:"unit"`
	Role string `json:"role"`
}

const (
	// CartridgeRole is the library media role of a cartridge image.
	CartridgeRole = "cartridge"
	// RomsetRole is the library media role of an arcade/multi-ROM set.
	RomsetRole = "romset"
)

// ValidMediaUnit reports whether unit is within the fes.computer unit index range.
func ValidMediaUnit(unit uint8) bool {
	return unit < uint8(generated.FesComputerMediaUnitCount)
}

// Valid reports whether the slot has a valid unit index and known library role.
func (s MediaSlot) Valid() bool {
	if !ValidMediaUnit(s.Unit) {
		return false
	}
	switch s.Role {
	case "blob", DiskRole, CassetteRole, HardDiskRole, FloppyRole, CDRole, CartridgeRole, "disc", RomsetRole:
		return true
	default:
		return false
	}
}

// Slot returns the capability's explicit (unit, role) key when it maps to a
// fes.computer media unit.
func (c CoreMediaCapability) Slot() (MediaSlot, bool) {
	if c.Unit == nil {
		return MediaSlot{}, false
	}
	slot := MediaSlot{Unit: *c.Unit, Role: c.Role}
	if !slot.Valid() {
		return MediaSlot{}, false
	}
	return slot, true
}

// DeclaredMediaSlots projects the explicit (unit, role) slots declared by a
// core package descriptor.
func DeclaredMediaSlots(descriptor corepackage.Descriptor) []MediaSlot {
	capabilities := DeclaredCoreMediaCapabilities(descriptor)
	slots := make([]MediaSlot, 0, len(capabilities))
	for _, cap := range capabilities {
		if slot, ok := cap.Slot(); ok {
			slots = append(slots, slot)
		}
	}
	return slots
}

// MediaSlotForUnit returns the (unit, role) slot key for an observed runtime
// media unit.
func MediaSlotForUnit(u MediaUnitStatus) (MediaSlot, bool) {
	if !u.Valid() {
		return MediaSlot{}, false
	}
	var role string
	switch u.Interface {
	case AtaDiskInterface():
		role = HardDiskRole
	case PcFloppyInterface():
		role = FloppyRole
	case AtapiCdInterface():
		role = CDRole
	case Apple2FloppyInterface(), C64DiskInterface(), AtariStFloppyInterface(), PcxtFloppyInterface(), SpectrumDiskInterface():
		role = DiskRole
	case C64TapeInterface(), SpectrumTapeInterface(), Zx81TapeInterface():
		role = CassetteRole
	case StorageRomLoadInterface():
		role = CartridgeRole
	case StorageRemovableInterface():
		role = DiskRole
	case StorageBlockInterface():
		role = HardDiskRole
	default:
		return MediaSlot{}, false
	}
	return MediaSlot{Unit: u.Unit, Role: role}, true
}

// CoreMediaCapabilities describes the host's supported interpretation of an
// installed package's declared contract. It is not a live target observation.
// ImportMaxBytes is storage policy, not a core's media capacity.
type CoreMediaCapabilities struct {
	PackageID      string                `json:"package_id"`
	Source         string                `json:"source"`
	Compatibility  string                `json:"compatibility"`
	ImportMaxBytes int64                 `json:"import_max_bytes"`
	Media          []CoreMediaCapability `json:"media"`
}

type CoreMediaCapability struct {
	Role      string          `json:"role"`
	Format    string          `json:"format"`
	MinBytes  int64           `json:"min_bytes"`
	MaxBytes  int64           `json:"max_bytes"`
	Interface RuntimeContract `json:"interface"`
	Transport string          `json:"transport"`
	// Unit is the fes.computer media unit a removable-media role occupies.
	Unit *uint8 `json:"unit,omitempty"`
	// Extensions lists accepted source file names for this package's media role.
	Extensions []string `json:"extensions,omitempty"`
}

// DeclaredCoreMediaCapabilities contains transport interpretations for known
// package ABI/interface declarations. It also reports machine-specific source
// formats when one shared unit uses different image formats, as with ZX80 .o
// and ZX81/Timex .p cassettes. Unknown interface versions cannot silently
// inherit legacy size limits or transport semantics. Optional declarations
// still require active runtime support at launch.
func DeclaredCoreMediaCapabilities(descriptor corepackage.Descriptor) []CoreMediaCapability {
	if descriptor.Format == 6 && descriptor.Media != nil && len(descriptor.Media.Slots) > 0 {
		return declaredFormat6Media(descriptor)
	}
	if ComputerMediaABI(descriptor.ABI.ID, descriptor.ABI.Major, descriptor.ABI.Minor) {
		return declaredComputerMedia(descriptor)
	}
	result := make([]CoreMediaCapability, 0)
	if !supportsBlobABI(descriptor.ABI.ID, descriptor.ABI.Major, descriptor.ABI.Minor) {
		return result
	}
	transport := "fes-simple-computer-mailbox"
	if descriptor.ABI.ID == "fes.application" {
		transport = "fes-application-mailbox"
	}
	if descriptor.ABI.ID == "fes.mister-shell" {
		transport = "fes-mister-shell-file-io"
	}
	legacyRequired, streamRequired := false, false
	for _, contract := range descriptor.Interfaces {
		if contract.Required && contract.Major == 1 && contract.Minor == 0 {
			legacyRequired = legacyRequired || contract.ID == "fes.media.blob"
			streamRequired = streamRequired || contract.ID == MediaStreamInterface().ID
		}
	}
	if legacyRequired && streamRequired {
		maximum := mediaStreamProfileMaximum(descriptor.Target.ProgrammingProfile)
		minimum := int64(1)
		if descriptor.Target.ProgrammingProfile == "mister-gameboy-v1" || descriptor.Target.ProgrammingProfile == "mister-snes-v1" {
			minimum = 32 << 10
		}
		if descriptor.Target.ProgrammingProfile == "mister-gba-v1" {
			minimum = GbaDiagnosticROMBytes
		}
		if descriptor.Target.ProgrammingProfile == "mister-pce-v1" {
			minimum = 8 << 10
		}
		if descriptor.Target.ProgrammingProfile == "mister-nes-v1" {
			minimum = 16 + 24*1024
		}
		return append(result, CoreMediaCapability{Role: "blob", Format: "raw", MinBytes: minimum,
			MaxBytes: maximum, Interface: MediaStreamInterface(),
			Transport: transport + "-stream-v1"})
	}
	for _, contract := range descriptor.Interfaces {
		if contract.ID == "fes.media.blob" && contract.Major == 1 && contract.Minor == 0 &&
			(descriptor.ABI.ID != "fes.application" || contract.Required) {
			return append(result, CoreMediaCapability{
				Role: "blob", Format: "raw", MinBytes: 1, MaxBytes: MaxDevelopmentMediaBytes,
				Interface: RuntimeContract{ID: contract.ID, Major: 1, Minor: 0},
				Transport: transport + "-v1",
			})
		}
	}
	return result
}

func supportsBlobABI(id string, major, minor int64) bool {
	// A MiSTer port behind fes.mister-shell 1.x takes a file as upstream's
	// Main_MiSTer sends it, at any minor of the shell.
	return (id == "fes.simple-computer" || id == "fes.application") && major == 1 && minor == 0 ||
		id == "fes.mister-shell" && major == 1
}

// declaredFormat6Media projects declarative format-6 [[media.slots]] into
// CoreMediaCapability entries so cartridge and removable units coexist (#743).
func declaredFormat6Media(descriptor corepackage.Descriptor) []CoreMediaCapability {
	result := make([]CoreMediaCapability, 0, len(descriptor.Media.Slots))
	for _, slot := range descriptor.Media.Slots {
		role := slot.Kind
		switch slot.Kind {
		case "disc":
			role = CDRole
		case "hard_disk":
			role = HardDiskRole
		}
		format := slot.Format
		if format == "" {
			format = "raw"
		}
		var unit *uint8
		if (slot.Transport == "removable" || slot.Transport == "block" || slot.Transport == "rom-load") &&
			slot.TargetIndex < int64(generated.FesComputerMediaUnitCount) {
			u := uint8(slot.TargetIndex)
			unit = &u
		}
		var exts []string
		if len(slot.Extensions) > 0 {
			exts = append([]string(nil), slot.Extensions...)
		}
		iface := RuntimeContract{ID: descriptor.ABI.ID, Major: uint16(descriptor.ABI.Major), Minor: uint16(descriptor.ABI.Minor)}
		if CoreV2ABI(descriptor.ABI.ID, descriptor.ABI.Major, descriptor.ABI.Minor) {
			switch slot.Transport {
			case "rom-load":
				iface = StorageRomLoadInterface()
			case "removable":
				iface = StorageRemovableInterface()
			case "block":
				iface = StorageBlockInterface()
			}
		} else if slot.Transport == "mister-ioctl" || slot.Transport == "mister-sd" {
			iface = MediaStreamInterface()
		}
		capability := CoreMediaCapability{
			Role:       role,
			Format:     format,
			MinBytes:   slot.MinBytes,
			MaxBytes:   slot.MaxBytes,
			Interface:  iface,
			Transport:  slot.Transport,
			Unit:       unit,
			Extensions: exts,
		}
		// A MiSTer core's menu has an entry for each type of file, but the
		// player has one place to put a file. Slots that differ only in the
		// types they take are one selection.
		if same := slices.IndexFunc(result, func(c CoreMediaCapability) bool {
			return unit == nil && c.Unit == nil && iface == MediaStreamInterface() && c.Interface == iface &&
				c.Role == role && c.Format == format && c.Transport == slot.Transport &&
				c.MinBytes == slot.MinBytes && c.MaxBytes == slot.MaxBytes && len(c.Extensions) > 0 && len(exts) > 0
		}); same >= 0 {
			result[same].Extensions = append(result[same].Extensions, exts...)
			continue
		}
		result = append(result, capability)
	}
	return result
}

// RequiresCoreMedia applies the application's explicit startup contract. Legacy
// computer packages retain their existing package-only launch behavior.
func RequiresCoreMedia(descriptor corepackage.Descriptor) bool {
	if descriptor.Format == 6 && descriptor.Media != nil {
		for _, slot := range descriptor.Media.Slots {
			if slot.Required {
				return true
			}
		}
		return false
	}
	if descriptor.ABI.ID != "fes.application" || descriptor.ABI.Major != 1 || descriptor.ABI.Minor != 0 {
		return false
	}
	for _, contract := range descriptor.Interfaces {
		if contract.ID == "fes.media.blob" && contract.Major == 1 && contract.Minor == 0 && contract.Required {
			return true
		}
	}
	return false
}

// FolderMedia is the media a computer package loads that a kit host can
// start from a games folder by inserting a file found there: every cassette
// unit, and the first removable disk drive (a floppy or disk unit that boots
// or LOADs, such as the Atari ST's A:, the C64's drive 8 or the Amiga's DF0:).
// Hard disks, CDs and the PC 386's floppy drives are set up on the machine.
func FolderMedia(descriptor corepackage.Descriptor) []CoreMediaCapability {
	if !ComputerMediaABI(descriptor.ABI.ID, descriptor.ABI.Major, descriptor.ABI.Minor) {
		return nil
	}
	var out []CoreMediaCapability
	var disk *CoreMediaCapability
	for _, c := range declaredComputerMedia(descriptor) {
		if c.Unit == nil || len(c.Extensions) == 0 {
			continue
		}
		switch {
		case c.Role == CassetteRole:
			out = append(out, c)
		case c.Role == DiskRole, c.Role == FloppyRole && c.Format == "adf":
			if disk == nil || *c.Unit < *disk.Unit {
				d := c
				disk = &d
			}
		}
	}
	if disk != nil {
		if disk.Interface == AtariStFloppyInterface() {
			// The host makes the sectors, or the raw tracks, from an IPF file
			// as it imports it.
			disk.Extensions = append(slices.Clone(disk.Extensions), ipfExtension)
		}
		out = append(out, *disk)
	}
	return out
}

// FolderMediaFor is the folder medium of descriptor that takes a file with
// extension (without the dot), if there is one.
func FolderMediaFor(descriptor corepackage.Descriptor, extension string) (CoreMediaCapability, bool) {
	ext := "." + strings.ToLower(strings.TrimPrefix(extension, "."))
	for _, c := range FolderMedia(descriptor) {
		if slices.Contains(c.Extensions, ext) {
			return c, true
		}
	}
	return CoreMediaCapability{}, false
}

// MaxLocalCoreEntryPackages bounds the installed packages that one request for
// a kit host entry can offer for a game.
const MaxLocalCoreEntryPackages = 64
