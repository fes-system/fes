package protocol

import "strings"

const NativeCaptureInterfaceID = "fes.capture.pc386-native"

// NativeCaptureCapable reports the recording surface that the runtime identified
// on the active package. The runtime offers it only to a pc386 machine (one
// that declares fes.pc386.machine), whatever its core id.
func NativeCaptureCapable(p *CorePackageStatus) bool {
	return p != nil && p.ABI == (RuntimeContract{ID: ComputerABIID, Major: 1, Minor: 1}) &&
		p.CoreID != "" &&
		(p.ProgrammingProfile == "fes-gp-v1" || p.ProgrammingProfile == "de25-linux-computer-v1") &&
		activeInterface(p, RuntimeContract{ID: NativeCaptureInterfaceID, Major: 1, Minor: 0})
}

func ValidCaptureSourceClock(clock string) bool {
	switch clock {
	case "de10", "de25-486sx", "de25-486dx", "de25-pcp5":
		return true
	default:
		return false
	}
}

func isASCIIWordChar(ch byte) bool {
	return (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '_'
}

// NativeCaptureSourceClock identifies the machine timestamp clock for a native-capture package.
func NativeCaptureSourceClock(programmingProfile, coreID, description string) string {
	switch programmingProfile {
	case "fes-gp-v1":
		return "de10"
	case "de25-linux-computer-v1":
		if coreID == "fes.pcp5" {
			return "de25-pcp5"
		}
		if coreID != "fes.pc386" {
			return ""
		}
		var seenSX, seenDX bool
		for i := 0; i < len(description); {
			if !isASCIIWordChar(description[i]) {
				i++
				continue
			}
			end := i + 1
			for end < len(description) && isASCIIWordChar(description[end]) {
				end++
			}
			switch strings.ToLower(description[i:end]) {
			case "486sx", "i486sx":
				seenSX = true
			case "486dx", "i486dx":
				seenDX = true
			}
			i = end
		}
		if seenDX && !seenSX {
			return "de25-486dx"
		}
		if seenSX && !seenDX {
			return "de25-486sx"
		}
		return ""
	default:
		return ""
	}
}

// NativeCaptureClockForActivation returns CaptureSourceClock when native capture is active on the core.
func NativeCaptureClockForActivation(programmingProfile, coreID, description string, interfaces []RuntimeInterface) string {
	for _, item := range interfaces {
		if item.ID == NativeCaptureInterfaceID && item.Major == 1 && item.Minor == 0 {
			return NativeCaptureSourceClock(programmingProfile, coreID, description)
		}
	}
	return ""
}

type NativeCaptureRequest struct {
	Action         string `json:"action"`
	CaptureID      string `json:"capture_id"`
	PackageID      string `json:"package_id"`
	CoreGeneration uint64 `json:"core_generation"`
	Port           uint16 `json:"port,omitempty"`
	Ticket         string `json:"ticket,omitempty"`
}

func (r NativeCaptureRequest) Valid() bool {
	if ValidateDigest(r.CaptureID) != nil || ValidateDigest(r.PackageID) != nil || r.CoreGeneration == 0 {
		return false
	}
	switch r.Action {
	case "start":
		return r.Port != 0 && ValidateDigest(r.Ticket) == nil
	case "status", "stop", "abort":
		return r.Port == 0 && r.Ticket == ""
	}
	return false
}

type NativeCaptureResult struct {
	CaptureID    string `json:"capture_id"`
	CaptureState string `json:"capture_state"`
	CaptureError string `json:"capture_error,omitempty"`
}

func (r NativeCaptureResult) Matches(id string) bool {
	if r.CaptureID != id || ValidateDigest(id) != nil {
		return false
	}
	switch r.CaptureState {
	case "complete", "running":
		return r.CaptureError == ""
	case "failed":
		return r.CaptureError != "" && len(r.CaptureError) <= 512
	}
	return false
}
