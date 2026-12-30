package protocol

import (
	"encoding/json"
	"errors"
)

// SessionFocus names who receives input while a session display is shown.
type SessionFocus string

const (
	SessionFocusMachine  SessionFocus = "machine"
	SessionFocusLauncher SessionFocus = "launcher"
)

// UnmarshalJSON refuses null and the empty string. A request reads the empty
// focus as an omitted one, so a focus that is present must name an owner.
func (f *SessionFocus) UnmarshalJSON(data []byte) error {
	var name string
	if err := json.Unmarshal(data, &name); err != nil {
		return err
	}
	if name == "" {
		return errors.New("session focus must not be null or empty")
	}
	*f = SessionFocus(name)
	return nil
}

// SessionDisplay is the running machine's launcher plane: whether it is
// composited over the machine picture, and who receives input. A closed
// plane always leaves input with the machine.
type SessionDisplay struct {
	Visible bool
	Focus   SessionFocus
}

var (
	// SessionDisplayClosed shows machine pixels only.
	SessionDisplayClosed = SessionDisplay{Focus: SessionFocusMachine}
	// SessionDisplayShown composites the plane while the machine keeps
	// input, as a surround around the machine picture does.
	SessionDisplayShown = SessionDisplay{Visible: true, Focus: SessionFocusMachine}
	// SessionDisplayFocused composites the plane and gives the launcher input.
	SessionDisplayFocused = SessionDisplay{Visible: true, Focus: SessionFocusLauncher}
)

func (d SessionDisplay) Valid() bool {
	return d == SessionDisplayClosed || d == SessionDisplayShown || d == SessionDisplayFocused
}

// SessionDisplayRequest changes the launcher plane on an existing core
// generation. A pointer distinguishes an explicit close from an omitted or
// null field. An omitted focus is the one visibility implies, launcher for a
// shown plane and machine for a closed one, so the hosts and kits that ship
// separately agree on every request but a surround's. A null or empty focus
// is not an omitted one and does not decode.
type SessionDisplayRequest struct {
	Visible *bool        `json:"visible"`
	Focus   SessionFocus `json:"focus,omitempty"`
}

// defaultSessionFocus is the focus a request without one asks for.
func defaultSessionFocus(visible bool) SessionFocus {
	if visible {
		return SessionFocusLauncher
	}
	return SessionFocusMachine
}

// NewSessionDisplayRequest names focus only when it differs from the default.
func NewSessionDisplayRequest(d SessionDisplay) SessionDisplayRequest {
	visible := d.Visible
	r := SessionDisplayRequest{Visible: &visible}
	if d.Focus != defaultSessionFocus(d.Visible) {
		r.Focus = d.Focus
	}
	return r
}

// Display returns the requested state, or false for an omitted visibility,
// an unknown focus or a closed plane with launcher focus.
func (r SessionDisplayRequest) Display() (SessionDisplay, bool) {
	if r.Visible == nil {
		return SessionDisplay{}, false
	}
	d := SessionDisplay{Visible: *r.Visible, Focus: r.Focus}
	if d.Focus == "" {
		d.Focus = defaultSessionFocus(d.Visible)
	}
	return d, d.Valid()
}

// SessionDisplayCapable uses the interfaces actually identified on the FPGA.
// A package declaration or the name of a machine does not grant this capability.
func SessionDisplayCapable(p *CorePackageStatus) bool {
	if p == nil {
		return false
	}
	coreV2 := activeCoreV2(p)
	simple := p.ABI == (RuntimeContract{ID: "fes.simple-computer", Major: 1})
	computer := ComputerMediaABI(p.ABI.ID, int64(p.ABI.Major), int64(p.ABI.Minor))
	misterShell := misterShellMachine(p)
	if !coreV2 && !simple && !computer && !applicationMachine(p) && !misterShell {
		return false
	}
	ddr, display, allocated, plane := false, false, false, false
	for _, i := range p.ActiveInterfaces {
		if (coreV2 || computer || misterShell) && i.ID == "fes.fabric.de25-scanout" && i.Major == 1 && i.Minor == 3 {
			allocated = true
		}
		if i.Major != 1 || i.Minor != 0 {
			continue
		}
		switch i.ID {
		case "fes.memory.hps-ddr":
			ddr = true
		case "fes.video.session-display":
			display = display || !coreV2
		case "fes.video.overlay":
			display = display || coreV2
		case "fes.fabric.video.display-plane":
			plane = true
		}
	}
	return display && (ddr || allocated && plane)
}

// applicationMachine is a running fes.application machine, such as the Coleco
// native shell. The idle MENU is also fes.application but never runs as a
// session.
func applicationMachine(p *CorePackageStatus) bool {
	return p.ABI == (RuntimeContract{ID: "fes.application", Major: 1})
}

func misterShellMachine(p *CorePackageStatus) bool {
	return p != nil && p.ABI.ID == "fes.mister-shell" && p.ABI.Major == 1
}

func (b DevelopmentMediaBinding) MatchesSessionDisplay(s Status) bool {
	if !b.Valid() || b.Stream || s.State != StateActive || !s.Development ||
		s.Recovery != "" || s.LastError != nil || s.CorePackage == nil ||
		s.CorePackage.PackageID != b.PackageID || s.CorePackage.Generation != b.Generation {
		return false
	}
	if !SessionDisplayCapable(s.CorePackage) {
		return false
	}
	// A cartridge machine, MiSTer shell, or fes.core 2.0 session has no unit-0 computer medium; its plane is the whole contract.
	if applicationMachine(s.CorePackage) || misterShellMachine(s.CorePackage) || activeCoreV2(s.CorePackage) {
		return true
	}
	// Preserve the existing blob and ZX81 tape paths. Other supported computers
	// use the same plane when their unit-0 interface and limits are observed;
	// MediaUnit only returns the pc386 ATA disk on fes.computer 1.1 with the
	// DE10 or DE25 paged size ceiling its active interfaces imply.
	if liveBlobCapable(s.CorePackage) || liveComputerZx81TapeCapable(s.CorePackage) || model3Display(s.CorePackage) {
		return true
	}
	// CD-only computers such as CD-i have no unit 0. Validate their
	// single ATAPI drive without bypassing a PC's primary disk checks.
	if len(s.CorePackage.MediaUnits) == 1 {
		if cd, ok := MediaUnit(s.CorePackage, AtapiCdUnit); ok && cd.Interface == AtapiCdInterface() {
			return true
		}
	}
	unit, ok := MediaUnit(s.CorePackage, 0)
	if !ok {
		return false
	}
	switch unit.Interface {
	case Apple2FloppyInterface(), C64DiskInterface(), AtariStFloppyInterface(), PcxtFloppyInterface(), SpectrumTapeInterface(), AtaDiskInterface():
		return true
	}
	return false
}

func SessionDisplayIdentityError() *APIError {
	return &APIError{Code: CodeBusy, Message: "launcher display requires the current active display-capable package generation", Phase: "admission"}
}

func SessionDisplayRequestError() *APIError {
	return &APIError{Code: CodeBadRequest, Message: "launcher display requires an explicit visible boolean, a matching focus and a package generation", Phase: "request"}
}
