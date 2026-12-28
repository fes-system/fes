package tenfoot

import (
	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// Crisp 16×16 integer-pixel Control Panel icons inspired by Amiga Workbench
// Prefs, Classic Mac Control Panels and Windows 95, snapped to the 2× pixel
// grid and rendered using the Retro palette.
//
// Legend:
//
//	'.' transparent
//	'k' #080810 (outline / ink)
//	'n' #101440 (deep navy screen)
//	'b' #264088 (retro cobalt)
//	'd' #46465A (bevel dark / chassis)
//	'g' #9696A6 (silver-grey body)
//	'l' #D6D6E2 (bevel light / chrome)
//	'w' #F0F0FA (bright off-white)
//	'c' #96DCFF (pale cyan)
//	'y' #FFD640 (bright gold)
//	'o' #FF8C20 (warm orange)
//	'r' #EE4C44 (CRT red / alert)
//	'e' #52E078 (CRT green / active)
var settingsPixelIcons = map[string][16]string{
	settingsSectionDisplay: {
		"................",
		".kkkkkkkkkkkkkk.",
		".knnnnnnnnnnnnk.",
		".kncccnnnnnnnnk.",
		".kncnnnnnnnnnnk.",
		".kncnnnoooonnnk.",
		".knnnnnooooynnk.",
		".knnnnnnnnnnynk.",
		".knnnnnnnnyyynk.",
		".knnnnnnnnnnnnk.",
		".kkkkkkkkkkkkkk.",
		".....dlllld.....",
		".....dddddd.....",
		"...kllllllllk...",
		"...kkkkkkkkkk...",
		"................",
	},
	settingsSectionEffects: {
		"...........yyyy.",
		".kkkkkkkkkkyook.",
		".knnnnnnnnnyook.",
		".knrrrrrrrrnnnk.",
		".knnnnnnnnnnnnk.",
		".kneeeeeeeennnk.",
		".knnnnnnnnnnnnk.",
		".knccccccccnnnk.",
		".knnnnnnnnnnnnk.",
		".knyyyyyyyynnnk.",
		".knnnnnnnnnnnnk.",
		".kkkkkkkkkkkkkk.",
		"....kllllllk....",
		"....kkkkkkkk....",
		"................",
		"................",
	},
	settingsSectionCoreOptions: {
		"................",
		"...k..k..k..k...",
		"...k..k..k..k...",
		".kkkkkkkkkkkkkk.",
		".knnnnnnnnnnnnk.",
		".knlllllllyylnk.",
		".knnnnnnnnnnnnk.",
		".knlleellllllnk.",
		".knnnnnnnnnnnnk.",
		".knlllllrrlllnk.",
		".knnnnnnnnnnnnk.",
		".kkkkkkkkkkkkkk.",
		"...k..k..k..k...",
		"...k..k..k..k...",
		"................",
		"................",
	},
	settingsSectionControllers: {
		"................",
		"................",
		"................",
		".kkkkkkkkkkkkkk.",
		".kllllllllllllk.",
		".kddddddddddddk.",
		".kddwddddddoook.",
		".kdwwwddkkddook.",
		".kddwddddyydddk.",
		".kdddddddyydddk.",
		".kddddddddddddk.",
		".kkkkkkkkkkkkkk.",
		"................",
		"................",
		"................",
		"................",
	},
	settingsSectionBluetooth: {
		"..kkkkkkkkkkkk..",
		"..kbbbbbbbbbbk..",
		"..kbbbbccbbbbk..",
		"..kbbbbccbbbbk..",
		"..kbbwwccwwbbk..",
		"..kbbbwwccwbbk..",
		"..kbbbbcyybbbk..",
		"..kbbbbcyybbbk..",
		"..kbbbwwccwbbk..",
		"..kbbwwccwwbbk..",
		"..kbbbbccbbbbk..",
		"..kbbbbccbbbbk..",
		"..kbbbbbbbbbbk..",
		"..kkkkkkkkkkkk..",
		"................",
		"................",
	},
	settingsSectionFolders: {
		"................",
		"................",
		".kkkkkk.........",
		".kyyyyk.........",
		".kkkkkkkkkkkkkk.",
		".kwwwwwwwwwwwwk.",
		".kyyyyyyyyyyyyk.",
		".kyyyyyyyyyyyyk.",
		".kyyyyyyyyyyyyk.",
		".kyyyyyyyyyyyyk.",
		".kooooooooooook.",
		".kooooooooooook.",
		".kkkkkkkkkkkkkk.",
		"................",
		"................",
		"................",
	},
	settingsSectionFirmware: {
		"....l..ll..l....",
		"....l..ll..l....",
		"...kkkkkkkkkk...",
		"...kddddddddk...",
		".llkdggggggdkll.",
		"...kdgccccgdk...",
		"...kdgcnncgdk...",
		"...kdgcnncgdk...",
		"...kdgccccgdk...",
		".llkdggggggdkll.",
		"...kddddddddk...",
		"...kkkkkkkkkk...",
		"....l..ll..l....",
		"....l..ll..l....",
		"................",
		"................",
	},
	settingsSectionStorage: {
		"..kkkkkkkkkkk...",
		"..kbbllllllbbk..",
		"..kbbllkkllbbbk.",
		"..kbbllkkllbbbk.",
		"..kbbllkkllbbbk.",
		"..kbbllllllbbbk.",
		"..kbbbbbbbbbbbk.",
		"..kbbbbbbbbbbbk.",
		"..kbwwwwwwwwbbk.",
		"..kbwoooooowbbk.",
		"..kbwwwwwwwwbbk.",
		"..kbwddddddwbbk.",
		"..kbwwwwwwwwbbk.",
		"..kkkkkkkkkkkkk.",
		"................",
		"................",
	},
	settingsSectionNetwork: {
		".....kkkkkk.....",
		".....kcccck.....",
		".....kcccck.....",
		".....kcccck.....",
		".....kkkkkk.....",
		".......yy.......",
		".......yy.......",
		"...yyyyyyyyyy...",
		"...yy......yy...",
		".kkkkkk..kkkkkk.",
		".keeeek..kcccck.",
		".keeeek..kcccck.",
		".keeeek..kcccck.",
		".kkkkkk..kkkkkk.",
		"................",
		"................",
	},
	settingsSectionUpdates: {
		"..kkkkkkkkkkkk..",
		"..kbbbbbbbbbbk..",
		"..kbbyyyyyybbk..",
		"..kbbbbbbbbbbk..",
		"..kkkkkkkkkkkk..",
		"..kllllllllllk..",
		"..klllyyyllllk..",
		"..kllyyyyylllk..",
		"..klllyyyllllk..",
		"..klllooollllk..",
		"..klllooollllk..",
		"..kllllllllllk..",
		"..kkkkkkkkkkkk..",
		"................",
		"................",
		"................",
	},
	settingsSectionAbout: {
		"..kkkkkkkkkkkk..",
		"..kbbbbbbbbbbk..",
		"..kbyyyyyybbbk..",
		"..kbbbbbbbbbbk..",
		"..kkkkkkkkkkkk..",
		"..kllllllllllk..",
		"..klkkklkkkkkk..",
		"..klkoolkddddk..",
		"..klkoolkllllk..",
		"..klkkklkddddk..",
		"..kllllllllllk..",
		"..kkkkkkkkkkkk..",
		"................",
		"................",
		"................",
		"................",
	},
	settingsSectionPower: {
		"................",
		"......kkkk......",
		"......krrk......",
		"..kkk.krrk.kkk..",
		".krrk.krrk.krrk.",
		"krrk..krrk..krrk",
		"krrk..krrk..krrk",
		"krk...krrk...krk",
		"krk...kkkk...krk",
		"krk..........krk",
		"krrk........krrk",
		"krrkk......kkrrk",
		".krrrkkkkkkrrrk.",
		"..krrrrrrrrrrk..",
		"...kkrrrrrrkk...",
		".....kkkkkk.....",
	},
	settingsSectionBrowse: {
		".kkkkkkkkkkkkkk.",
		".kbbbbbbbbbbbbk.",
		".kbyybbccbbeebk.",
		".kkkkkkkkkkkkkk.",
		".klcccllloooolk.",
		".klcccllloooolk.",
		".kllllllllllllk.",
		".kleeelllyyyylk.",
		".kleeelllyyyylk.",
		".kllllllllllllk.",
		".kkkkkkkkkkkkkk.",
		"................",
		"................",
		"................",
		"................",
		"................",
	},
	settingsSectionOverrides: {
		"..kkkkkkkkkkkk..",
		"..kyyyyyyyyyyk..",
		"..kyoooooooooyk.",
		"..kkkkkkkkkkkk..",
		"..kllllllllllk..",
		"..klooolkkkkkk..",
		"..klooolkcccck..",
		"..kllllllllllk..",
		"..klooolkkkkkk..",
		"..klooolkyyyyk..",
		"..kllllllllllk..",
		"..kkkkkkkkkkkk..",
		"................",
		"................",
		"................",
		"................",
	},
}

func settingsIconPalette(ch byte, dimmed bool) (gfx.Color, bool) {
	var c gfx.Color
	switch ch {
	case 'k':
		c = gfx.RGB(8, 8, 16)
	case 'n':
		c = gfx.RGB(16, 20, 64)
	case 'b':
		c = gfx.RGB(38, 64, 136)
	case 'd':
		c = gfx.RGB(70, 70, 90)
	case 'g':
		c = gfx.RGB(150, 150, 166)
	case 'l':
		c = gfx.RGB(214, 214, 226)
	case 'w':
		c = gfx.RGB(240, 240, 250)
	case 'c':
		c = gfx.RGB(150, 220, 255)
	case 'y':
		c = gfx.RGB(255, 214, 64)
	case 'o':
		c = gfx.RGB(255, 140, 32)
	case 'r':
		c = gfx.RGB(238, 76, 68)
	case 'e':
		c = gfx.RGB(82, 224, 120)
	default:
		return gfx.Color{}, false
	}
	if dimmed {
		// Muted cool monochrome-slate tint for kit-wide tiles when scoped.
		lum := uint8((int(c.R)*3 + int(c.G)*6 + int(c.B)) / 10)
		c = gfx.RGB(uint8(int(lum)*7/10+24), uint8(int(lum)*7/10+24), uint8(int(lum)*8/10+30))
	}
	return c, true
}

// drawSettingsPixelIcon draws the 16×16 icon for section at (x, y) with each
// pixel drawn as px×px screen pixels, coalescing horizontal runs.
func drawSettingsPixelIcon(dev gfx.Device, iconID string, x, y, px int, dimmed bool) {
	if px < 1 {
		px = 1
	}
	sprite, ok := settingsPixelIcons[iconID]
	if !ok {
		sprite = settingsPixelIcons[settingsSectionAbout]
	}
	for row := 0; row < 16; row++ {
		line := sprite[row]
		col := 0
		for col < len(line) && col < 16 {
			ch := line[col]
			c, draw := settingsIconPalette(ch, dimmed)
			run := 1
			for col+run < len(line) && col+run < 16 && line[col+run] == ch {
				run++
			}
			if draw {
				dev.FillRect(gfx.Rect{
					X: float32(x + col*px),
					Y: float32(y + row*px),
					W: float32(run * px),
					H: float32(px),
				}, c)
			}
			col += run
		}
	}
}
