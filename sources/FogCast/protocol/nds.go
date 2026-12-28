// SPDX-License-Identifier: GPL-3.0-or-later
package protocol

import (
	"strconv"
	"strings"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol/internal/generated"
)

const (
	NDSCore                   = "fes.nds"
	NDSProfile                = "de25-linux-computer-v1"
	NDSPlatform        System = "nds"
	NDSCardHeader             = "X-FogCast-NDS-Card"
	ImageRoleHeader           = "X-FogCast-Image-Role"
	NDSLoaderInterface        = "fes.fabric.de25-nds-loader"
)

// DeclaresNDS checks the DS binding on a validated DE25 computer package.
// The runtime enforces the full board contract at admission.
func DeclaresNDS(d corepackage.Descriptor) bool {
	capture := false
	for _, i := range d.Interfaces {
		if i.ID == "fes.capture.de25-native" && i.Major == 1 && i.Minor == 0 && !i.Required {
			capture = true
		}
	}
	return capture && (d.Format == 2 || d.Format == 6) && d.Core.ID == NDSCore &&
		d.Target.Platform == "de25_nano" && d.Target.ProgrammingProfile == NDSProfile &&
		ComputerABI(d.ABI.ID, d.ABI.Major, d.ABI.Minor) &&
		declaresRequired(d, RuntimeContract{ID: NDSLoaderInterface, Major: 1}) &&
		declaresRequired(d, RuntimeContract{ID: "fes.memory.hps-ddr", Major: 1}) &&
		declaresRequired(d, RuntimeContract{ID: "fes.fabric.de25-hps-window", Major: 1})
}

// DS cards are byte-addressed. A trimmed card can end inside a sector.
func AdmitNDSCardSize(n int64) bool { return n >= 512 && n <= 512<<20 }

func ValidNDSSaveBytes(n uint32) bool {
	switch n {
	case 512, 8192, 65536, 262144, 524288, 1048576:
		return true
	}
	return false
}

// NDSSystem identifies all three private images selected by the host. A
// zero value requests direct boot with the built-in profile. The launcher
// cannot supply system files or their hashes through a game request.
type NDSSystem struct {
	BIOS7, BIOS9, Firmware string
}

const (
	NDSBIOS7Bytes    = int64(generated.FesDe25NdsLoaderBios7Bytes)
	NDSBIOS9Bytes    = int64(generated.FesDe25NdsLoaderBios9Bytes)
	NDSFirmwareBytes = int64(generated.FesDe25NdsLoaderFirmwareBytes)
)

func (s NDSSystem) valid() bool {
	return s == (NDSSystem{}) || ValidateDigest(s.BIOS7) == nil && ValidateDigest(s.BIOS9) == nil && ValidateDigest(s.Firmware) == nil
}

// NDSCard binds one exact image to the selected backup capacity.
type NDSCard struct {
	SHA256    string    `json:"card_sha256"`
	SaveBytes uint32    `json:"save_bytes"`
	System    NDSSystem `json:"-"`
}

// NDSSelection names the installed package and exact catalog card.
// File locations remain local to the service and the kit.
type NDSSelection struct {
	PackageID string `json:"package_id"`
	NDSCard
}

func (s NDSSelection) Valid() bool {
	return ValidateDigest(s.PackageID) == nil && s.NDSCard.Valid()
}

func (c NDSCard) Valid() bool {
	return ValidateDigest(c.SHA256) == nil && ValidNDSSaveBytes(c.SaveBytes) && c.System.valid()
}

func (c NDSCard) header() string {
	v := c.SHA256 + ":" + strconv.FormatUint(uint64(c.SaveBytes), 10)
	if c.System != (NDSSystem{}) {
		v += ":" + c.System.BIOS7 + ":" + c.System.BIOS9 + ":" + c.System.Firmware
	}
	return v
}

func parseNDSCard(value string) (*NDSCard, bool) {
	parts := strings.SplitN(value, ":", 6)
	if len(parts) != 2 && len(parts) != 5 {
		return nil, false
	}
	n, err := strconv.ParseUint(parts[1], 10, 32)
	c := &NDSCard{SHA256: parts[0], SaveBytes: uint32(n)}
	if len(parts) == 5 {
		c.System = NDSSystem{BIOS7: parts[2], BIOS9: parts[3], Firmware: parts[4]}
	}
	return c, err == nil && c.Valid() && c.header() == value
}

// NDSActive identifies a DS session with the loader and both memory contracts.
// DS backup is separate from removable media units.
func NDSActive(p *CorePackageStatus) bool {
	return activeComputer(p) && p.CoreID == NDSCore && p.ProgrammingProfile == NDSProfile && len(p.MediaUnits) == 0 &&
		activeInterface(p, RuntimeContract{ID: NDSLoaderInterface, Major: 1}) &&
		activeInterface(p, RuntimeContract{ID: "fes.memory.hps-ddr", Major: 1}) &&
		activeInterface(p, RuntimeContract{ID: "fes.fabric.de25-hps-window", Major: 1})
}
