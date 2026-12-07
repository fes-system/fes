package protocol

// NativeCaptureCapable reports the recording surface that the runtime identified
// on the active package. The runtime offers it only to a pc386 machine (one
// that declares fes.pc386.machine), whatever its core id.
func NativeCaptureCapable(p *CorePackageStatus) bool {
	return p != nil && p.ABI == (RuntimeContract{ID: ComputerABIID, Major: 1, Minor: 1}) &&
		p.CoreID != "" &&
		(p.ProgrammingProfile == "fes-gp-v1" || p.ProgrammingProfile == "de25-linux-computer-v1") &&
		activeInterface(p, RuntimeContract{ID: "fes.capture.pc386-native", Major: 1, Minor: 0})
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
