package protocol

import (
	"regexp"

	"github.com/fes-system/fes/sources/software/corepackage"
)

const (
	CodeCorruptData      ErrorCode = "CORRUPT_DATA"
	CodeIncompatibleData ErrorCode = "INCOMPATIBLE_DATA"
	CodeStaleRevision    ErrorCode = "STALE_REVISION"
	CodeSaveFailed       ErrorCode = "SAVE_FAILED"
)

type PaddleSpeed uint16

const (
	PaddleSlow PaddleSpeed = iota
	PaddleNormal
	PaddleFast
)

func (s PaddleSpeed) Valid() bool { return s <= PaddleFast }

// CoreData describes durable target data. It never reports an uncommitted live score.
// A Pong record carries paddle speed and best rally. A fes.pc386.machine
// record is keyed by its library game and carries the machine settings; its
// Pong fields read zero.
type CoreData struct {
	PackageID    string                `json:"package_id"`
	CoreID       string                `json:"core_id"`
	Layout       *RuntimeContract      `json:"layout"`
	Mode         string                `json:"mode"`
	Revision     string                `json:"revision"`
	PaddleSpeed  PaddleSpeed           `json:"paddle_speed"`
	BestRally    uint16                `json:"best_rally"`
	GameID       string                `json:"game_id,omitempty"`
	Machine      *MachineSettings      `json:"machine,omitempty"`
	PcxtMachine  *PcxtMachineSettings  `json:"pcxt_machine,omitempty"`
	MachineModel *MachineModelSettings `json:"machine_model,omitempty"`
}

// CoreDataInspection binds data to the exact archive admitted on the target.
type CoreDataInspection struct {
	CoreData
	Descriptor corepackage.Descriptor `json:"descriptor"`
}

// CoreSettingsUpdate changes the next launch's settings: Pong's paddle speed,
// or, with exactly one of the machine fields set, a library game's machine
// settings.
type CoreSettingsUpdate struct {
	ExpectedPackageID string                `json:"expected_package_id"`
	ExpectedRevision  string                `json:"expected_revision"`
	PaddleSpeed       PaddleSpeed           `json:"paddle_speed"`
	GameID            string                `json:"game_id,omitempty"`
	Machine           *MachineSettings      `json:"machine,omitempty"`
	PcxtMachine       *PcxtMachineSettings  `json:"pcxt_machine,omitempty"`
	MachineModel      *MachineModelSettings `json:"machine_model,omitempty"`
}

// Applied reports whether a result committed exactly this update.
func (u CoreSettingsUpdate) Applied(d CoreData) bool {
	if d.Mode != "persistent" || d.Revision == "absent" {
		return false
	}
	if machineRecords(d.Machine, d.PcxtMachine, d.MachineModel) != machineRecords(u.Machine, u.PcxtMachine, u.MachineModel) {
		return false
	}
	switch {
	case u.Machine != nil:
		return d.Machine != nil && *d.Machine == *u.Machine && d.GameID == u.GameID
	case u.PcxtMachine != nil:
		return d.PcxtMachine != nil && *d.PcxtMachine == *u.PcxtMachine && d.GameID == u.GameID
	case u.MachineModel != nil:
		return d.MachineModel != nil && *d.MachineModel == *u.MachineModel && d.GameID == u.GameID
	}
	return d.PaddleSpeed == u.PaddleSpeed
}

// MachineRecord reports an update of a library game's machine settings, not of
// Pong's paddle speed.
func (u CoreSettingsUpdate) MachineRecord() bool {
	return machineRecords(u.Machine, u.PcxtMachine, u.MachineModel) != 0
}

// machineRecords counts the machine layouts present; a record has at most one.
func machineRecords(pc386 *MachineSettings, pcxt *PcxtMachineSettings, model *MachineModelSettings) int {
	n := 0
	for _, set := range []bool{pc386 != nil, pcxt != nil, model != nil} {
		if set {
			n++
		}
	}
	return n
}

var coreDataDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)
var coreDataID = regexp.MustCompile(`^[a-z][a-z0-9_.-]{0,95}$`)

func ValidCoreDataRevision(value string) bool {
	return value == "absent" || coreDataDigest.MatchString(value)
}
func (u CoreSettingsUpdate) Valid() bool {
	if !coreDataDigest.MatchString(u.ExpectedPackageID) || !ValidCoreDataRevision(u.ExpectedRevision) {
		return false
	}
	if machineRecords(u.Machine, u.PcxtMachine, u.MachineModel) > 1 {
		return false
	}
	if u.Machine != nil {
		return ValidMediaGameID(u.GameID) && u.Machine.Valid() && u.PaddleSpeed == 0
	}
	if u.PcxtMachine != nil {
		return ValidMediaGameID(u.GameID) && u.PcxtMachine.Valid() && u.PaddleSpeed == 0
	}
	if u.MachineModel != nil {
		return ValidMediaGameID(u.GameID) && u.MachineModel.Valid() && u.PaddleSpeed == 0
	}
	return u.GameID == "" && u.PaddleSpeed.Valid()
}
func (d CoreData) Valid() bool {
	if !coreDataDigest.MatchString(d.PackageID) || !coreDataID.MatchString(d.CoreID) || !ValidCoreDataRevision(d.Revision) || !d.PaddleSpeed.Valid() {
		return false
	}
	if machineRecords(d.Machine, d.PcxtMachine, d.MachineModel) > 1 {
		return false
	}
	if d.PcxtMachine != nil {
		return d.PcxtMachine.Valid() && ValidMediaGameID(d.GameID) && d.Mode == "persistent" &&
			d.Layout != nil && *d.Layout == PcxtMachineInterface() && d.PaddleSpeed == 0 && d.BestRally == 0
	}
	if d.MachineModel != nil {
		return d.MachineModel.Valid() && ValidMediaGameID(d.GameID) && d.Mode == "persistent" &&
			d.Layout != nil && *d.Layout == MachineModelInterface() && d.PaddleSpeed == 0 && d.BestRally == 0
	}
	if d.Machine != nil || d.GameID != "" {
		return d.Machine != nil && d.Machine.Valid() && ValidMediaGameID(d.GameID) && d.Mode == "persistent" &&
			d.Layout != nil && *d.Layout == Pc386MachineInterface() && d.PaddleSpeed == 0 && d.BestRally == 0
	}
	switch d.Mode {
	case "persistent":
		return d.Layout != nil && coreDataID.MatchString(d.Layout.ID) && d.Layout.Major > 0
	case "volatile":
		return d.Layout == nil && d.Revision == "absent" && d.PaddleSpeed == PaddleNormal && d.BestRally == 0
	default:
		return false
	}
}
func (d CoreDataInspection) Valid() bool {
	if !d.CoreData.Valid() || corepackage.ValidateDescriptor(d.Descriptor) != nil || d.CoreID != d.Descriptor.Core.ID {
		return false
	}
	if d.Layout == nil {
		return true
	}
	for _, i := range d.Descriptor.Interfaces {
		if i.Required && i.ID == d.Layout.ID && i.Major == int64(d.Layout.Major) && i.Minor == int64(d.Layout.Minor) {
			return true
		}
	}
	return false
}
