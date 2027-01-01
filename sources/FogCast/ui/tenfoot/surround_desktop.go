package tenfoot

import (
	"image"
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"golang.org/x/image/vector"
)

type desktopProfile struct {
	family, model string
	top, shade    gfx.Color
}

var desktopProfiles = map[string]desktopProfile{
	"megadrive":     {"megadrive", "MEGA DRIVE", gfx.RGB(44, 45, 50), gfx.RGB(15, 16, 20)},
	"n64":           {"n64", "NINTENDO", gfx.RGB(80, 82, 89), gfx.RGB(38, 39, 45)},
	"neogeo":        {"neogeo", "NEO GEO", gfx.RGB(42, 40, 39), gfx.RGB(16, 15, 16)},
	"psx":           {"psx", "PlayStation", gfx.RGB(202, 204, 205), gfx.RGB(139, 144, 149)},
	"segacd":        {"segacd", "MEGA-CD", gfx.RGB(55, 56, 62), gfx.RGB(19, 20, 26)},
	"cdi":           {"cdi", "CD-i", gfx.RGB(66, 72, 76), gfx.RGB(27, 31, 34)},
	"dreamcast":     {"dreamcast", "Dreamcast", gfx.RGB(248, 246, 236), gfx.RGB(192, 190, 181)},
	"amiga-cd32":    {"cd32", "CD32", gfx.RGB(74, 76, 82), gfx.RGB(27, 28, 34)},
	"atari-st":      {"atari-st", "520ST", gfx.RGB(201, 205, 206), gfx.RGB(145, 151, 154)},
	"pcxt":          {"pcxt", "XT", gfx.RGB(218, 205, 179), gfx.RGB(171, 159, 137)},
	"pc286":         {"pc", "286", gfx.RGB(218, 205, 179), gfx.RGB(171, 159, 137)},
	"pc386":         {"pc", "386", gfx.RGB(227, 224, 210), gfx.RGB(171, 170, 160)},
	"pcp5":          {"pc", "P5", gfx.RGB(227, 224, 210), gfx.RGB(171, 170, 160)},
	"amiga":         {"amiga", "500", gfx.RGB(235, 228, 209), gfx.RGB(185, 174, 151)},
	"amiga-500plus": {"amiga", "500+", gfx.RGB(235, 228, 209), gfx.RGB(185, 174, 151)},
	"amiga-600":     {"amiga", "600", gfx.RGB(246, 242, 228), gfx.RGB(196, 192, 178)},
	"amiga-1200":    {"amiga", "1200", gfx.RGB(246, 242, 228), gfx.RGB(196, 192, 178)},
}

func desktopCase(id string) string {
	if system := protocol.CartridgeSystem(id); system != "" {
		return string(system)
	}
	switch id {
	case protocol.MisterPsxCore:
		return "psx"
	case protocol.MisterMegaCDCore:
		return "segacd"
	}
	key := strings.TrimSuffix(canonicalOverrideSystemKey(id), "-ntsc")
	if key == "amiga-1200-030" || key == "amiga-1200-030-fpu" {
		return "amiga-1200"
	}
	if _, ok := desktopProfiles[key]; ok {
		return key
	}
	return ""
}

type desktopDrive struct{ medium, label string }

// Slots are ordered A, B, CD (DF0, DF1 on Amiga). Fixed disks aren't
// removable media and do not get a badge.
func desktopSlot(machine string, unit uint8, iface protocol.RuntimeContract) (int, desktopDrive) {
	switch desktopProfiles[machine].family {
	case "atari-st":
		if unit == protocol.AtariStFloppyUnit && iface == protocol.AtariStFloppyInterface() {
			return 0, desktopDrive{"st-floppy", "A:"}
		}
	case "pcxt":
		if unit == protocol.PcxtFloppyUnit && iface == protocol.PcxtFloppyInterface() {
			return 0, desktopDrive{"pc-525", "A:"}
		}
	case "cdi":
		if unit == protocol.AtapiCdUnit && iface == protocol.AtapiCdInterface() {
			return 2, desktopDrive{"cdi-disc", "CD-i"}
		}
	case "cd32":
		if unit == protocol.AtapiCdUnit && iface == protocol.AtapiCdInterface() {
			return 2, desktopDrive{"cd32-disc", "CD"}
		}
	case "pc":
		if unit == protocol.AtapiCdUnit && iface == protocol.AtapiCdInterface() {
			return 2, desktopDrive{"cd-rom", "CD-ROM"}
		}
		if iface == protocol.PcFloppyInterface() {
			switch unit {
			case protocol.PcFloppyUnitA:
				return 0, desktopDrive{"pc-35", "A:"}
			case protocol.PcFloppyUnitB:
				return 1, desktopDrive{"pc-525", "B:"}
			}
		}
	case "amiga":
		if iface == protocol.PcFloppyInterface() && protocol.PcFloppyUnit(unit) {
			return int(unit - protocol.PcFloppyUnitA), desktopDrive{"amiga-floppy", protocol.PcFloppyDriveName(unit, protocol.AdfDisks)}
		}
	}
	return 0, desktopDrive{}
}

func desktopDrives(s hostclient.SessionResult, machine string, system protocol.System) (drives [3]desktopDrive) {
	// A display transition may arrive before the next status poll.
	if cart := protocol.CartridgeSystem(s.CorePackage.CoreID); cart != "" && string(cart) == machine {
		if s.State == "active" && !s.MediaEjected && (s.CorePackage.CartridgeLoaded || system == cart) {
			drives[0] = desktopDrive{machine + "-cart", "CART"}
		}
		return
	}
	if len(s.CorePackage.MediaUnits) > 0 {
		for _, u := range hostclient.LiveMediaUnits(s.CorePackage) {
			if u.State == protocol.MediaUnitReady {
				i, d := desktopSlot(machine, u.Unit, u.Interface)
				if d.medium != "" {
					drives[i] = d
				}
			}
		}
		return
	}
	// The host retains the scanned game ID for a direct disc launch. Its
	// system prefix distinguishes Sega CD from 32X on the same core.
	// A bare package or a firmware upload alone is not a mounted disc.
	if len(s.MountedMedia) == 0 && !s.MediaEjected && s.State == "active" {
		switch {
		case machine == "psx" && system == protocol.PsxPlatform:
			drives[0] = desktopDrive{"psx-disc", "CD-ROM"}
		case machine == "segacd" && system == protocol.MegaCDPlatform:
			drives[0] = desktopDrive{"segacd-disc", "MEGA-CD"}
		}
	}
	for _, u := range s.MountedMedia {
		if !u.Mounted {
			continue
		}
		var iface protocol.RuntimeContract
		switch u.Format {
		case "dreamcast-gdi":
			if machine == "dreamcast" && u.Unit == 0 {
				drives[0] = desktopDrive{"gd-rom", "GD-ROM"}
			}
			continue
		case "atari-st-floppy":
			iface = protocol.AtariStFloppyInterface()
		case "pcxt-floppy":
			iface = protocol.PcxtFloppyInterface()
		case "pc-floppy":
			iface = protocol.PcFloppyInterface()
		case "atapi-cd":
			iface = protocol.AtapiCdInterface()
		default:
			continue
		}
		i, d := desktopSlot(machine, u.Unit, iface)
		if d.medium != "" {
			drives[i] = d
		}
	}
	return
}

func drawDesktopPanel(dev gfx.Device, s SurroundSnapshot, cx int, right bool) {
	ink, lip, slot := gfx.RGB(44, 48, 55), gfx.RGB(245, 242, 225), gfx.RGB(70, 67, 61)
	box := func(x, y, w, h int, c gfx.Color) { fillRectI(dev, image.Rect(cx+x, y, cx+x+w, y+h), c) }
	plaque := func(y, h int, c gfx.Color) {
		box(-51, y, 102, h+2, lip)
		box(-51, y, 102, h, slot)
		box(-49, y+2, 98, h-4, c)
	}
	profile := desktopProfiles[s.Machine]
	switch profile.family {
	case "megadrive", "n64", "neogeo":
		ink = drawCartConsole(dev, profile, cx, right)
	case "dreamcast", "cd32", "psx", "segacd", "cdi":
		ink = drawDiscConsole(dev, profile, cx, right)
	case "atari-st":
		// Sloping banks of deep louvers and the silver 520ST nameplate.
		vents := shapeMask("st-vents", 104, 140, func(r *vector.Rasterizer) {
			for x := float32(0); x < 70; x += 11 {
				for _, y := range []float32{0, 76} {
					r.MoveTo(x+31, y)
					r.LineTo(x+37, y)
					r.LineTo(x+6, y+64)
					r.LineTo(x, y+64)
					r.ClosePath()
				}
			}
		})
		drawShape(dev, vents, cx-49, 40, lip)
		drawShape(dev, vents, cx-51, 38, slot)
		if !right {
			plaque(557, 78, gfx.RGB(209, 213, 213))
			caseLegend(dev, cx, 589, "ATARI", 23, ink)
			box(-42, 597, 84, 3, gfx.RGB(59, 112, 159))
			caseLegend(dev, cx, 625, profile.model, 20, ink)
		}
	case "amiga":
		for y := 34; y < 151; y += 8 {
			box(-46, y, 92, 5, lip)
			box(-46, y, 92, 3, slot)
		}
		if !right {
			caseLegend(dev, cx, 575, "AMIGA", 25, ink)
			for i, c := range amigaStripe {
				box(-45+i*18, 586, 18, 6, c)
			}
			caseLegend(dev, cx, 629, profile.model, 26, ink)
		}
	default:
		for y := 36; y < 122; y += 12 {
			box(-48, y, 96, 7, lip)
			box(-48, y, 96, 5, slot)
		}
		if !right {
			plaque(537, 100, ink)
			caseLegend(dev, cx, 571, "PC", 20, lip)
			box(-40, 581, 80, 2, gfx.RGB(130, 152, 174))
			caseLegend(dev, cx, 624, profile.model, 34, gfx.RGB(127, 239, 188))
		}
	}
	if !right {
		return
	}
	count := 0
	for _, d := range s.Drives {
		if d.medium != "" {
			count++
		}
	}
	y := 302 - (count-1)*74
	for _, d := range s.Drives {
		if d.medium == "" {
			continue
		}
		drawMachineMedium(dev, rectI{cx - 55, y, 110, 91}, d.medium)
		caseLegend(dev, cx, y+118, d.label, 19, ink)
		y += 148
	}
}

var amigaStripe = [...]gfx.Color{gfx.RGB(214, 55, 47), gfx.RGB(243, 138, 49), gfx.RGB(242, 198, 54), gfx.RGB(68, 153, 95), gfx.RGB(44, 126, 180)}
