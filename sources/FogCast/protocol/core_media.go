package protocol

import "github.com/fes-system/fes/sources/software/corepackage"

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

// RequiresCoreMedia applies the application's explicit startup contract. Legacy
// computer packages retain their existing package-only launch behavior.
func RequiresCoreMedia(descriptor corepackage.Descriptor) bool {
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
