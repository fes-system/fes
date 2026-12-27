package corecatalog

import (
	"fmt"

	"github.com/fes-system/fes/sources/software/protocol"
)

type RuntimeABI struct {
	ID         string
	Major      int64
	Minor      int64
	Interfaces []InterfaceContract
}

type RuntimeCapabilities struct {
	Platform            string
	ProgrammingProfiles []string
	ABIs                []RuntimeABI
}

type CompatibilityStatus string

const (
	CompatReady               CompatibilityStatus = "ready"
	CompatNeedsSoftwareUpdate CompatibilityStatus = "needs-software-update"
	CompatUnsupportedBoard    CompatibilityStatus = "unsupported-board"
	CompatIncompatibleRuntime CompatibilityStatus = "incompatible-runtime"
)

type CoreCompatibility struct {
	Core             CoreV2
	Status           CompatibilityStatus
	Reason           string
	RequiredSoftware *SoftwareV2
}

// EvaluateCoreCompatibility classifies each catalog core against the kit's
// live board, programming profiles, ABIs, and per-ABI advertised interfaces.
func EvaluateCoreCompatibility(idx IndexV2, caps RuntimeCapabilities) []CoreCompatibility {
	profiles := make(map[string]bool, len(caps.ProgrammingProfiles))
	for _, p := range caps.ProgrammingProfiles {
		profiles[p] = true
	}

	out := make([]CoreCompatibility, 0, len(idx.Cores))
	for _, c := range idx.Cores {
		out = append(out, evaluateCore(c, idx.KitSoftware, caps, profiles))
	}
	return out
}

// FilterCoresForRuntime evaluates catalog cores and optionally excludes entries
// targeting a different board platform.
func FilterCoresForRuntime(idx IndexV2, caps RuntimeCapabilities, includeOtherBoards bool) []CoreCompatibility {
	evaluated := EvaluateCoreCompatibility(idx, caps)
	if includeOtherBoards {
		return evaluated
	}
	filtered := make([]CoreCompatibility, 0, len(evaluated))
	for _, item := range evaluated {
		if item.Status == CompatUnsupportedBoard {
			continue
		}
		filtered = append(filtered, item)
	}
	return filtered
}

func matchingRuntimeABI(abis []RuntimeABI, required ABIContract) *RuntimeABI {
	for i := range abis {
		candidate := &abis[i]
		if required.ID == protocol.ComputerABIID {
			if protocol.ComputerMediaABI(required.ID, required.Major, required.Minor) &&
				protocol.ComputerMediaABI(candidate.ID, candidate.Major, candidate.Minor) &&
				candidate.Minor >= required.Minor {
				return candidate
			}
			continue
		}
		if protocol.MisterShellABIServes(candidate.ID, candidate.Major, candidate.Minor, required.ID, required.Major, required.Minor) {
			return candidate
		}
		if candidate.ID == required.ID && candidate.Major == required.Major && candidate.Minor == required.Minor {
			return candidate
		}
	}
	return nil
}

func evaluateCore(c CoreV2, software []SoftwareV2, caps RuntimeCapabilities, profiles map[string]bool) CoreCompatibility {
	if c.Compatibility.Platform != caps.Platform {
		return CoreCompatibility{
			Core:   c,
			Status: CompatUnsupportedBoard,
			Reason: fmt.Sprintf("targets %s (this FES is %s)", c.Compatibility.Platform, caps.Platform),
		}
	}

	matched := matchingRuntimeABI(caps.ABIs, c.Compatibility.ABI)
	if matched == nil {
		return CoreCompatibility{
			Core:   c,
			Status: CompatIncompatibleRuntime,
			Reason: fmt.Sprintf("requires ABI %s %d.%d", c.Compatibility.ABI.ID, c.Compatibility.ABI.Major, c.Compatibility.ABI.Minor),
		}
	}

	ifaces := make(map[InterfaceContract]bool, len(matched.Interfaces))
	for _, iface := range matched.Interfaces {
		ifaces[iface] = true
	}
	for _, req := range c.Compatibility.RequiredInterfaces {
		if !ifaces[req] {
			return CoreCompatibility{
				Core:   c,
				Status: CompatIncompatibleRuntime,
				Reason: fmt.Sprintf("missing runtime interface %s %d.%d", req.ID, req.Major, req.Minor),
			}
		}
	}

	if !profiles[c.Compatibility.ProgrammingProfile] {
		if sw := findSoftwareAddingProfile(software, caps.Platform, c.Compatibility.ProgrammingProfile); sw != nil {
			swCopy := *sw
			return CoreCompatibility{
				Core:             c,
				Status:           CompatNeedsSoftwareUpdate,
				Reason:           fmt.Sprintf("requires FES software update (%s) for %s", sw.Version, c.Compatibility.ProgrammingProfile),
				RequiredSoftware: &swCopy,
			}
		}
		return CoreCompatibility{
			Core:   c,
			Status: CompatIncompatibleRuntime,
			Reason: fmt.Sprintf("unsupported programming profile %s", c.Compatibility.ProgrammingProfile),
		}
	}

	return CoreCompatibility{
		Core:   c,
		Status: CompatReady,
	}
}

func findSoftwareAddingProfile(software []SoftwareV2, platform, profile string) *SoftwareV2 {
	for i := range software {
		if software[i].Platform != platform {
			continue
		}
		for _, added := range software[i].AddedProfiles {
			if added == profile {
				return &software[i]
			}
		}
	}
	return nil
}
