package tenfoot

import (
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/rooms"
)

// libraryBlockTag is the short name of what stops a title playing, for a
// cell tag and the Details headline. The full sentence stays
// rooms.LaunchBlockCopy.
func libraryBlockTag(block hostclient.LaunchBlock) string {
	switch block {
	case "":
		return ""
	case hostclient.LaunchBrowseOnly:
		return "Browse only"
	case hostclient.LaunchSourceOffline:
		return "Offline"
	case hostclient.LaunchUnreadable:
		return "Can't be read"
	case hostclient.LaunchMissingPackage:
		return "Needs core package"
	case hostclient.LaunchMissingFirmware:
		return "Needs BIOS"
	case hostclient.LaunchMissingROM:
		return "Needs a cartridge"
	case hostclient.LaunchMissingVideo:
		return "Needs a video part"
	case hostclient.LaunchMissingExpansion:
		return "Needs an expansion"
	case hostclient.LaunchLeaseHeld:
		return rooms.InUseStatus
	case hostclient.LaunchDistant:
		return "Not on this machine"
	case hostclient.LaunchEnsureProgress:
		return loungeStateChecking
	default:
		return "Can't play here"
	}
}

func libraryGameBlockTag(game hostclient.Game) string {
	if game.LaunchBlock() == hostclient.LaunchMissingFirmware && game.ROMRole == protocol.FirmwareRole {
		return "Needs firmware"
	}
	return libraryBlockTag(game.LaunchBlock())
}

// readinessCopy is the readiness row of Details: the state name, a short
// headline and the sentence that explains it or names the remedy.
type readinessCopy struct {
	State    string
	Headline string
	Explain  string
}

func detailReadiness(d rooms.Destination) readinessCopy {
	if d.Status == colecoRunningDestinationStatus {
		return readinessCopy{State: loungeStateUnavailable, Headline: d.Status, Explain: d.Action}
	}
	c := readinessCopy{State: readinessName(d.Availability)}
	switch d.Kind {
	case rooms.KindCore:
		if d.Confirm() == rooms.ConfirmLaunchCore && d.CorePending {
			return readinessCopy{State: loungeStateChecking, Headline: strings.TrimSpace(d.Status), Explain: pendingCoreCopy}
		}
		if d.Confirm() == rooms.ConfirmLaunchCore {
			return readinessCopy{State: loungeStateReady, Headline: playsOnThisTV}
		}
		if d.Confirm() == rooms.ConfirmWait {
			return readinessCopy{State: loungeStateChecking, Headline: strings.TrimSpace(d.Status)}
		}
		c.State = loungeStateUnavailable
		c.Headline, c.Explain = coreBlockedCopy(d)
		return c
	case rooms.KindFamily:
		return readinessCopy{State: c.State, Headline: strings.TrimSpace(d.Status), Explain: strings.TrimSpace(d.Action)}
	case rooms.KindRoom, rooms.KindAction, rooms.KindUnresolved:
		if d.Availability != rooms.AvailChecking {
			return readinessCopy{}
		}
	}
	switch c.State {
	case loungeStateReady:
		// Only a paired kit's own launch has a known picture: the
		// classifier says so in Status. Elsewhere the pill stands alone.
		if d.Status == playsOnThisTV {
			c.Headline = playsOnThisTV
		}
	case loungeStateChecking:
		c.Headline = strings.TrimSpace(d.Status)
	case loungeStateNeedsChoice:
		c.Headline = strings.TrimSpace(d.Status)
		c.Explain = strings.TrimSpace(d.Action)
	case loungeStateUnavailable:
		switch {
		case d.LeaseHeld || d.Status == rooms.InUseStatus:
			c.Headline, c.Explain = rooms.InUseStatus, rooms.InUseDetail
		case d.Status == machineStatusUnknown:
			// The title itself can play. The headline names the unknown kit
			// status; the remedy is the same sentence Confirm shows.
			c.Headline = machineStatusUnknown
			c.Explain = strings.TrimSpace(d.Action)
			if c.Explain == "" || c.Explain == c.Headline {
				c.Explain = "Wait for your FES to answer before starting anything."
			}
		case d.Availability == rooms.AvailMissing:
			c.Headline, c.Explain = "Not in the library", strings.TrimSpace(d.Status)
		default:
			block := hostclient.LaunchBlock("")
			if len(d.Matches) > 0 {
				block = d.Matches[0].LaunchBlock()
			}
			if len(d.Matches) > 0 {
				c.Headline = libraryGameBlockTag(d.Matches[0])
			} else {
				c.Headline = libraryBlockTag(block)
			}
			if c.Headline == "" {
				c.Headline = "Can't play here"
			}
			c.Explain = strings.TrimSpace(d.Status)
		}
	}
	return c
}

// drawDetailReadiness draws the readiness row on the Library Details pane and
// returns the height it used. maxY keeps it inside a collapsed pane.
func drawDetailReadiness(dev gfx.Device, labels map[string]gpuTexture, used map[string]struct{}, x, y, w, maxY int, d rooms.Destination) int {
	c := detailReadiness(d)
	if c.State == "" && c.Headline == "" {
		return 0
	}
	text := loungeText
	secondary := loungeSecondary
	rowH := gfx.TextHeight(20)
	lineX := x
	if c.State != "" {
		if y+gfx.TextHeightWeight(detailPill.px, gfx.WeightBold)+detailPill.px/2 > maxY {
			return 0
		}
		pw, h := statePill(dev, labels, used, x, y, c.State, detailPill)
		lineX += pw + 12
		rowH = max(rowH, h)
	}
	loungeLine(dev, labels, used, lineX, y+(rowH-gfx.TextHeight(20))/2, x+w-lineX, 20, false, text, c.Headline)
	height := rowH + 6
	if c.Explain != "" && y+height+gfx.TextHeight(20) <= maxY {
		height += loungeLine(dev, labels, used, x, y+height, w, 20, false, secondary, c.Explain) + 4
	}
	return height
}

// kitPlayState is what the launcher knows about the kit for a Library
// launch: a paired client, whether that kit's status is unknown, and
// whether another session holds it.
type kitPlayState struct {
	Paired  bool
	Unknown bool
	Foreign bool
}

// classifyLibraryGame classifies one title as startLaunchGameLocked treats
// it: a paired kit whose status is unknown, or that another session holds,
// refuses before the catalog block is considered.
// The header, list rows, cover cells, Details and Confirm all use it.
//
// A paired client launches on its own target, so a Ready title plays on this
// kit's HDMI output; Status then says so.
func classifyLibraryGame(game hostclient.Game, k kitPlayState) rooms.Destination {
	d := libraryPlayDestination(game)
	if d.Availability != rooms.AvailReady || missingFirmwareGame(game) {
		return d
	}
	switch {
	case k.Unknown:
		d.Availability = rooms.AvailUnavailable
		d.Status = machineStatusUnknown
		d.Action = "Wait for your FES to answer before starting anything."
	case k.Foreign:
		d.Availability = rooms.AvailUnavailable
		d.LeaseHeld = true
		d.Status = rooms.InUseStatus
		d.Action = rooms.InUseDetail
	case k.Paired:
		d.Status = playsOnThisTV
	}
	return d
}
