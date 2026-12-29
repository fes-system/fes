// Package sessiondisplayipc coordinates launcher display transitions between
// the kit agent and launcher on the same machine.
package sessiondisplayipc

import (
	"errors"
	"github.com/fes-system/fes/sources/software/protocol"
	"strings"
	"unicode"
)

const LauncherSocket = "/run/fogcast/launcher-display.sock"

var ErrUnsupported = errors.New("session display IPC is unsupported on this platform")

// DirectMedia scopes presentation to one loaded package. Only the system
// crosses the local display socket, never the launching host's game ID.
type DirectMedia struct {
	PackageID  string
	Generation uint64
	System     protocol.System
}

func (m DirectMedia) For(id string, generation uint64) protocol.System {
	if id != "" && generation != 0 && m.PackageID == id && m.Generation == generation {
		return m.System
	}
	return ""
}

func DirectSystem(coreID, gameID string) protocol.System {
	if !protocol.ValidMediaGameID(gameID) {
		return ""
	}
	prefix, rest, ok := strings.Cut(gameID, "-")
	if !ok || rest == "" {
		return ""
	}
	system := protocol.System(prefix)
	switch coreID {
	case protocol.MisterPsxCore:
		if system == protocol.PsxPlatform {
			return system
		}
	case protocol.MisterMegaCDCore:
		if system == protocol.MegaCDPlatform || system == protocol.Sega32XPlatform {
			return system
		}
	}
	return ""
}

type Transition struct {
	MediaSystem   protocol.System         `json:"media_system,omitempty"`
	PackageID     string                  `json:"package_id"`
	Generation    uint64                  `json:"generation"`
	TargetID      string                  `json:"target_id,omitempty"`
	Display       protocol.SessionDisplay `json:"display"`
	LeaseAdmitted bool                    `json:"lease_admitted,omitempty"`
}

func (t Transition) Valid() bool {
	switch t.MediaSystem {
	case "", protocol.PsxPlatform, protocol.MegaCDPlatform, protocol.Sega32XPlatform, protocol.SystemMegaDrive, protocol.N64Platform, protocol.NeoGeoPlatform:
	default:
		return false
	}
	if len(t.PackageID) != 64 || t.Generation == 0 || !t.Display.Valid() || len(t.TargetID) > 256 || strings.TrimSpace(t.TargetID) != t.TargetID {
		return false
	}
	for _, c := range t.PackageID {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'f') {
			return false
		}
	}
	for _, c := range t.TargetID {
		if unicode.IsControl(c) {
			return false
		}
	}
	return true
}

type Outcome string

const (
	Applied  Outcome = "applied"
	Rejected Outcome = "rejected"
	Unknown  Outcome = "unknown"
)

func (o Outcome) valid() bool { return o == Applied || o == Rejected || o == Unknown }
