package protocol

import (
	"github.com/fes-system/fes/sources/software/protocol/internal/generated"
	"net/http"
	"regexp"
)

const MediaGameHeader = "X-FogCast-Media-Game"
const MediaBaseHeader = "X-FogCast-Media-Base"
const MediaExtensionHeader = "X-FogCast-Media-Extension"

var mediaGameID = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// MediaDataStatus is the explicit library binding owned by the runtime.
// The immutable imported base image is never overwritten.
type MediaDataStatus struct {
	Mode        string `json:"mode"`
	GameID      string `json:"game_id"`
	BaseMediaID string `json:"base_media_id"`
	Revision    string `json:"revision"`
}

func (s MediaDataStatus) Valid() bool {
	return s.Mode == "persistent" && ValidMediaGameID(s.GameID) && ValidateDigest(s.BaseMediaID) == nil && ValidCoreDataRevision(s.Revision)
}
func ValidMediaGameID(id string) bool { return len(id) <= 256 && mediaGameID.MatchString(id) }
func AtariStFloppyWriteInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaAtariStFloppyWriteID, Major: generated.FesComputerInterfaceMediaAtariStFloppyWriteMajor, Minor: generated.FesComputerInterfaceMediaAtariStFloppyWriteMinor}
}
func PcxtFloppyWriteInterface() RuntimeContract {
	return RuntimeContract{ID: generated.FesComputerInterfaceMediaPcxtFloppyWriteID, Major: generated.FesComputerInterfaceMediaPcxtFloppyWriteMajor, Minor: generated.FesComputerInterfaceMediaPcxtFloppyWriteMinor}
}
func MediaWriteCapable(p *CorePackageStatus) bool {
	return p != nil && ComputerMediaABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor)) &&
		((activeInterface(p, AtariStFloppyInterface()) && activeInterface(p, AtariStFloppyWriteInterface())) ||
			(int64(p.ABI.Minor) >= ComputerExtendedMinor && activeInterface(p, C64DiskInterface()) && activeInterface(p, C64DiskWriteInterface())) ||
			(int64(p.ABI.Minor) >= int64(generated.FesComputerExtendedAbiMinor) && activeInterface(p, PcxtFloppyInterface()) && activeInterface(p, PcxtFloppyWriteInterface())))
}

// FloppyWriteUnitCapable requires the matching write extension for this unit.
func FloppyWriteUnitCapable(p *CorePackageStatus, unit MediaUnitStatus) bool {
	if !activeComputer(p) || !unit.Valid() || !activeInterface(p, unit.Interface) {
		return false
	}
	switch unit.Interface {
	case C64DiskInterface():
		return unit.Unit == C64DiskUnit && int64(p.ABI.Minor) >= ComputerExtendedMinor && activeInterface(p, C64DiskWriteInterface())
	case AtariStFloppyInterface():
		return unit.Unit == AtariStFloppyUnit && activeInterface(p, AtariStFloppyWriteInterface())
	case PcxtFloppyInterface():
		return unit.Unit == PcxtFloppyUnit && int64(p.ABI.Minor) >= int64(generated.FesComputerExtendedAbiMinor) && activeInterface(p, PcxtFloppyWriteInterface())
	}
	return false
}

// PersistentMediaUnitCapable admits a durable binding only for the writable
// C64, ST or PC/XT floppy, or the fixed ATA disk, whose binding cannot be checkpointed live.
func PersistentMediaUnitCapable(p *CorePackageStatus, unit MediaUnitStatus) bool {
	if !activeComputer(p) || unit.Persistence == nil || !unit.Valid() || !activeInterface(p, unit.Interface) {
		return false
	}
	switch unit.Interface {
	case C64DiskInterface(), AtariStFloppyInterface(), PcxtFloppyInterface():
		return FloppyWriteUnitCapable(p, unit)
	case AtaDiskInterface():
		return ComputerAtaDiskABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor)) && unit.Unit == AtaDiskUnit && !unit.CanSave()
	case PcFloppyInterface():
		return ComputerAtaDiskABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor)) && PcFloppyUnit(unit.Unit) && !unit.CanSave()
	default:
		return false
	}
}

// PersistentMediaBound reports any valid durable disk binding, including the
// pc386 fixed disk. MediaDataBound remains the live-save floppy predicate.
func PersistentMediaBound(p *CorePackageStatus) bool {
	if !activeComputer(p) {
		return false
	}
	for _, unit := range p.MediaUnits {
		if PersistentMediaUnitCapable(p, unit) {
			return true
		}
	}
	return false
}

// SaveOnStop selects the longer deadline for a bound disk or DS cartridge
// backup. DS readback uses the loader and has no removable media unit.
func SaveOnStop(p *CorePackageStatus) bool {
	return PersistentMediaBound(p) || (NDSActive(p) && p.PersistenceMode == "persistent")
}

// PersistentMediaStatusValid accepts a bound persistent unit, the empty
// fixed ATA unit reported before a library disk is loaded, or a pc386,
// PC/XT or family core package whose machine record alone makes it persistent.
func PersistentMediaStatusValid(p *CorePackageStatus) bool {
	if !activeComputer(p) {
		return false
	}
	if activeInterface(p, RuntimeContract{ID: NDSLoaderInterface, Major: 1}) {
		return NDSActive(p)
	}
	if PersistentMediaBound(p) {
		return true
	}
	if !ComputerAtaDiskABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor)) {
		return false
	}
	if (activeInterface(p, Pc386MachineInterface()) || activeInterface(p, MachineModelInterface())) &&
		!activeInterface(p, AtaDiskInterface()) {
		return true
	}
	if activeInterface(p, PcxtMachineInterface()) && !activeInterface(p, AtaDiskInterface()) {
		if !activeInterface(p, PcxtFloppyInterface()) {
			return true
		}
		unit, ok := MediaUnit(p, PcxtFloppyUnit)
		return ok && unit.Interface == PcxtFloppyInterface() && unit.Persistence == nil
	}
	unit, ok := MediaUnit(p, AtaDiskUnit)
	return ok && unit.Interface == AtaDiskInterface() && !unit.CanSave() && unit.Persistence == nil &&
		(unit.State == MediaUnitEmpty || unit.State == MediaUnitLoading)
}

func MediaDataBound(p *CorePackageStatus) bool {
	if !MediaWriteCapable(p) {
		return false
	}
	for _, u := range p.MediaUnits {
		if PersistentMediaUnitCapable(p, u) && u.Interface != AtaDiskInterface() {
			return true
		}
	}
	return false
}

// MatchesForSave admits only a ready durable floppy in the same active
// generation. A retained save failure permits one explicit Save; other media
// and input operations continue to use the error-free Matches predicate.
func (b MediaUnitBinding) MatchesForSave(s Status) bool {
	if s.LastError != nil && (s.LastError.Code != CodeSaveFailed || s.LastError.Phase != "save") {
		return false
	}
	s.LastError = nil // Identity validation uses a copy, never clears published status.
	if !b.Matches(s) || b.Unit != AtariStFloppyUnit || !MediaWriteCapable(s.CorePackage) || s.CorePackage.PersistenceMode != "persistent" {
		return false
	}
	u, ok := MediaUnit(s.CorePackage, b.Unit)
	return ok && PersistentMediaUnitCapable(s.CorePackage, u) && u.CanSave() && u.State == MediaUnitReady && u.Persistence.Valid()
}

// MatchesSaveResult requires a confirmed, error-free checkpoint for the same
// durable game/base binding. Only its valid revision may change.
func (b MediaUnitBinding) MatchesSaveResult(before, after Status) bool {
	if !b.MatchesForSave(before) || after.LastError != nil || !b.MatchesForSave(after) {
		return false
	}
	old, _ := MediaUnit(before.CorePackage, b.Unit)
	current, _ := MediaUnit(after.CorePackage, b.Unit)
	return old.Interface == current.Interface && old.MinBytes == current.MinBytes && old.MaxBytes == current.MaxBytes && ValidateDigest(current.Persistence.Revision) == nil && old.Persistence.GameID == current.Persistence.GameID && old.Persistence.BaseMediaID == current.Persistence.BaseMediaID
}

// LibraryMediaBinding names an immutable base and a stable library entry.
// Development InsertMedia deliberately carries no durable binding. Unit 0 is
// the ST or PC/XT drive; units 1 and 2 are pc386's A: and B:, which alone
// take WriteProtected.
type LibraryMediaBinding struct {
	MediaUnitBinding
	GameID         string
	BaseMediaID    string
	WriteProtected bool
}

func (b LibraryMediaBinding) Valid() bool {
	return b.MediaUnitBinding.Valid() && (b.Unit == AtariStFloppyUnit || PcFloppyUnit(b.Unit)) &&
		(!b.WriteProtected || PcFloppyUnit(b.Unit)) && ValidMediaGameID(b.GameID) && ValidateDigest(b.BaseMediaID) == nil
}

// AdmitsSize checks the image size against the binding's drive. Which
// machine it is, and so which of a floppy drive's formats, is not in the binding.
func (b LibraryMediaBinding) AdmitsSize(size int64) bool {
	if PcFloppyUnit(b.Unit) {
		return PcFloppyUnitTakes(b.Unit, size)
	}
	return AdmitLibraryFloppySize(size)
}
func (b LibraryMediaBinding) SetHeaders(h http.Header) {
	b.MediaUnitBinding.SetHeaders(h)
	h.Set(MediaGameHeader, b.GameID)
	h.Set(MediaBaseHeader, b.BaseMediaID)
	if b.WriteProtected {
		h.Set(MediaWriteProtectHeader, "1")
	}
}
func LibraryMediaHeaders(h http.Header) (LibraryMediaBinding, bool) {
	unit, ok := MediaUnitHeaders(h)
	games, bases, protect := h.Values(MediaGameHeader), h.Values(MediaBaseHeader), h.Values(MediaWriteProtectHeader)
	if !ok || len(games) != 1 || len(bases) != 1 || len(protect) > 1 || (len(protect) == 1 && protect[0] != "1") {
		return LibraryMediaBinding{}, false
	}
	b := LibraryMediaBinding{MediaUnitBinding: unit, GameID: games[0], BaseMediaID: bases[0], WriteProtected: len(protect) == 1}
	return b, b.Valid()
}

// CloneMediaUnits isolates the optional durable metadata from status owners.
func CloneMediaUnits(units []MediaUnitStatus) []MediaUnitStatus {
	if len(units) == 0 {
		return nil
	}
	out := append([]MediaUnitStatus(nil), units...)
	for i := range out {
		if saveable := out[i].Saveable; saveable != nil {
			copy := *saveable
			out[i].Saveable = &copy
		}
		if p := out[i].Persistence; p != nil {
			copy := *p
			out[i].Persistence = &copy
		}
	}
	return out
}
