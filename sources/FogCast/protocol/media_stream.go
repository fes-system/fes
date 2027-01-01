package protocol

import "github.com/fes-system/fes/sources/software/protocol/internal/generated"

const MaxDeclaredMediaStreamBytes int64 = int64(generated.FesSimpleComputerMediaStreamGuaranteedMaxBytes)

func MediaStreamInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesSimpleComputerInterfaceMediaBlobStreamID, Major: generated.FesSimpleComputerInterfaceMediaBlobStreamMajor, Minor: generated.FesSimpleComputerInterfaceMediaBlobStreamMinor}
}

const MaxMediaStreamBytes int64 = int64(generated.FesSimpleComputerMediaStreamMaxBytes)

// MaxMisterBootOverheadBytes reserves room ahead of a MiSTer port's game
// stream for its FESBOOT1 envelope and user-supplied boot ROMs so a 32 MiB
// game (such as a GBA cartridge) launches alongside its BIOS (#724).
const MaxMisterBootOverheadBytes int64 = 4 << 20

const PceCDPlatform System = "pcecd"
const MisterFesPCECore = "mister.fes-pce"

// PceDiscExtension identifies the two read-only streams on the DE25 port.
// The host converts CUE and CHD into the private pcd format before upload.
func PceDiscExtension(ext string) bool {
	return ext == "iso" || ext == "pcd"
}

const MegaCDPlatform System = "segacd"
const Sega32XPlatform System = "32x"
const MegaCDProfile = "mister-megacd-v1"
const MisterMegaCDCore = "mister.megacd"

// NeoGeoPlatform games are .neo cartridges. The host joins each one with the
// user's own BIOS into one FESNEO1 stream for the MiSTer port's runtime.
const NeoGeoPlatform System = "neogeo"
const MisterNeoGeoCore = "mister.neogeo"
const MisterShellProfile = "de25-mister-shell-v1"

// N64Platform games are cartridge dumps. The host puts the user's own console
// boot ROMs ahead of each one for the MiSTer port's runtime.
const N64Platform System = "n64"
const MisterN64Core = "mister.n64"
const MisterMegaDriveCore = "mister.megadrive"

// CartridgeSystem identifies shells with a dedicated cartridge input.
// It says nothing about whether a game is currently loaded.
func CartridgeSystem(coreID string) System {
	switch coreID {
	case MisterMegaDriveCore:
		return SystemMegaDrive
	case MisterN64Core:
		return N64Platform
	case MisterNeoGeoCore:
		return NeoGeoPlatform
	}
	return ""
}

// ArcadePlatform games are MiSTer .mra files. Each names the MiSTer port it
// runs on and the MAME zips the host assembles that core's downloads from.
const ArcadePlatform System = "arcade"

// MisterShellABIServes reports a runtime's fes.mister-shell ABI that runs a
// package built for the shell 1.x minor it declares. Each package carries
// its own shell image, and the runtime drives every minor from 3 up to its
// own (libmister-runtime admits the same range), so a newer runtime keeps
// loading ports built for an older shell.
func MisterShellABIServes(runtimeID string, runtimeMajor, runtimeMinor int64, packageID string, packageMajor, packageMinor int64) bool {
	return runtimeID == "fes.mister-shell" && packageID == runtimeID && runtimeMajor == 1 && packageMajor == 1 &&
		packageMinor >= 3 && packageMinor <= runtimeMinor
}

// PsxPlatform discs launch on the PSX port behind the DE25 MiSTer shell.
const PsxPlatform System = "psx"

// AmigaCD32Platform discs start on the Amiga CD32 cores.
const AmigaCD32Platform System = "amiga-cd32"
const MisterPsxCore = "mister.psx"
const (
	GbaDiagnosticROMBytes = 32 << 10
	GbaRetailROMBytes     = 8 << 20
	GbaFlashROMBytes      = 16 << 20
)

func IsDirectCDPlatform(system System) bool {
	return system == PceCDPlatform || system == MegaCDPlatform || system == PsxPlatform
}

// MisterShellActive reports a MiSTer port behind the DE25 shell. Its media is
// bound to its game: the runtime keeps the game's battery save or memory card
// under that binding, and a disc or cartridge may then pass 32 MiB.
func MisterShellActive(p *CorePackageStatus) bool {
	return p != nil && p.ProgrammingProfile == MisterShellProfile
}

// IsDirectMediaPlatform is a platform whose scanned games launch straight on
// an installed core package, the host building the media with firmware or, for
// an arcade game, from its MAME zips.
func IsDirectMediaPlatform(system System) bool {
	return IsDirectCDPlatform(system) || system == Sega32XPlatform || system == NeoGeoPlatform || system == N64Platform || system == ArcadePlatform || system == DreamcastPlatform || system == Model3Platform
}

const PceCDMaxBytes int64 = 900 << 20

// StreamTransportLimit admits larger, content-bound streams at the wire
// boundary. The active package independently controls its actual capacity.
func (b DevelopmentMediaBinding) StreamTransportLimit() int64 {
	if b.GameID != "" {
		return PceCDMaxBytes
	}
	return MaxMediaStreamBytes
}

const maxLargeCartridgeStreamBytes int64 = 4 << 20

type MediaStreamCapability struct {
	Interface  RuntimeContract `json:"interface"`
	MinBytes   uint32          `json:"min_bytes"`
	MaxBytes   uint32          `json:"max_bytes"`
	ChunkBytes uint32          `json:"chunk_bytes"`
}

func (c *MediaStreamCapability) Valid() bool {
	return c.validWithin(MaxMediaStreamBytes)
}

func (c *MediaStreamCapability) ValidForProfile(profile string) bool {
	// Disc-capable MiSTer shell ports can advertise the raw-CD bound.
	if profile == "mister-pce-v1" || profile == MegaCDProfile || profile == MisterShellProfile {
		return c.validWithin(PceCDMaxBytes)
	}
	return c.Valid()
}

func (c *MediaStreamCapability) validWithin(maximum int64) bool {
	return c != nil && c.Interface == MediaStreamInterface() &&
		c.MinBytes == generated.FesSimpleComputerMediaStreamMinBytes &&
		c.MaxBytes >= generated.FesSimpleComputerMediaStreamGuaranteedMaxBytes && int64(c.MaxBytes) <= maximum &&
		c.ChunkBytes == generated.FesSimpleComputerMediaStreamChunkMaxBytes
}

func (b DevelopmentMediaBinding) AcceptsSize(s Status, size int64) bool {
	if !b.Matches(s) || size < 1 {
		return false
	}
	if !b.Stream {
		return size <= MaxDevelopmentMediaBytes
	}
	c := s.CorePackage.MediaStream
	maxBytes := int64(c.MaxBytes)
	if MisterShellActive(s.CorePackage) && s.CorePackage.CoreID == MisterFesPCECore {
		if PceDiscExtension(b.Extension) {
			// Older software can mistake a small ISO for a writable save.
			// Only the read-only drive advertises the full disc limit.
			if b.GameID == "" || maxBytes != PceCDMaxBytes {
				return false
			}
		} else {
			maxBytes = min(maxBytes, MaxMediaStreamBytes+MaxMisterBootOverheadBytes)
		}
	}
	declaredMax := mediaStreamProfileMaximum(s.CorePackage.ProgrammingProfile)
	if (s.CorePackage.ProgrammingProfile == "mister-pce-v1" || s.CorePackage.ProgrammingProfile == MisterShellProfile) &&
		b.GameID != "" {
		declaredMax = PceCDMaxBytes
	}
	if b.GameID == "" && (s.CorePackage.ProgrammingProfile == MegaCDProfile ||
		(MisterShellActive(s.CorePackage) && s.CorePackage.CoreID == MisterMegaCDCore)) {
		return false
	}
	if s.CorePackage.ProgrammingProfile == "mister-gba-v1" {
		if b.GameID == "" {
			if size != GbaDiagnosticROMBytes {
				return false
			}
		} else if size != GbaRetailROMBytes && size != GbaFlashROMBytes {
			return false
		}
	}
	maxBytes = min(maxBytes, declaredMax)
	return size >= int64(c.MinBytes) && size <= maxBytes && size <= b.StreamTransportLimit()
}

func MediaStreamCapable(p *CorePackageStatus) bool {
	if !DevelopmentMediaCapable(p) || !p.MediaStream.ValidForProfile(p.ProgrammingProfile) {
		return false
	}
	for _, i := range p.ActiveInterfaces {
		if (RuntimeContract{ID: i.ID, Major: i.Major, Minor: i.Minor}) == MediaStreamInterface() {
			return true
		}
	}
	return false
}

func mediaStreamProfileMaximum(profile string) int64 {
	if profile == "mister-megadrive-v1" || profile == "mister-snes-v1" {
		return maxLargeCartridgeStreamBytes
	}
	if profile == "mister-gameboy-v1" {
		return 64 << 10
	}
	if profile == MegaCDProfile {
		return PceCDMaxBytes
	}
	if profile == "mister-pce-v1" {
		return 1 << 20
	}
	if profile == "mister-nes-v1" {
		return 16 + 40*1024
	}
	if profile == "mister-gba-v1" {
		return GbaFlashROMBytes
	}
	if profile == "mister-sms-v1" {
		return 512 << 10
	}
	// A MiSTer port's core takes what its upstream takes; the stream's own
	// limit is the only bound.
	if profile == MisterShellProfile {
		return MaxMediaStreamBytes
	}
	return MaxDeclaredMediaStreamBytes
}
