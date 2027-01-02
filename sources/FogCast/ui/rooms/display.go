// Package rooms runs creator-defined menu "rooms": sandboxed Lua scripts that
// describe a themed browse/launch screen. A room never touches a gfx.Device;
// each frame it appends primitives to a Frame that the launcher replays, so
// the same script works on every backend and hit-testing reads the frame.
package rooms

import (
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/gfx"
)

// OpKind is one display-list primitive.
type OpKind uint8

const (
	OpRect OpKind = iota + 1
	OpImage
	OpText
	OpClipPush
	OpClipPop
	OpBlend
)

// Op is one recorded draw call in logical pixels.
type Op struct {
	Kind  OpKind
	X, Y  float32
	W, H  float32
	Color gfx.Color

	// Image is the handle key for OpImage; Src is an optional source crop.
	Image string
	Src   *gfx.Rect

	// Text fields for OpText. MaxW 0 means unbounded; Align is left, center
	// or right and is resolved against X by the replayer. Face is the UI
	// face the text draws in.
	Text  string
	Size  int
	Face  gfx.Weight
	MaxW  int
	Align string

	Blend gfx.BlendMode
}

// Hit is a pointer region registered by the script for one frame.
type Hit struct {
	ID         string
	X, Y, W, H float32
}

// Frame is everything a room drew this tick.
type Frame struct {
	Clear    gfx.Color
	HasClear bool
	Ops      []Op
	Hits     []Hit
}

// HitAt returns the topmost (last registered) hit region containing (x, y).
func (f Frame) HitAt(x, y float32) (Hit, bool) {
	for i := len(f.Hits) - 1; i >= 0; i-- {
		h := f.Hits[i]
		if x >= h.X && y >= h.Y && x < h.X+h.W && y < h.Y+h.H {
			return h, true
		}
	}
	return Hit{}, false
}

// Action is a request a script made of the launcher during the last call.
type Action struct {
	Kind              ActionKind
	PackageID         string
	ExpectedPackageID string
	ExpectedMediaID   string
	GameID            string
	Title             string // the chosen game's name (ActionCoreSettings)
	InitialGameID     string
	InitialCoreID     string
	CoreID            string
	RoomID            string
	Place             string
	Platform          string
	CoreIDs           []string
	Systems           []string
	FamilyID          string
	FamilyLabel       string
	Model             protocol.KitHostModel // of a family core to start
	FirstUse          bool
	Collection        string
	Layout            string
	SessionID         string
	FlightID          string
	MediaBinding      protocol.DevelopmentMediaBinding
	// MediaID and MediaName name the library medium ActionChangeDisk puts in.
	MediaID      string
	MediaName    string
	MediaUnit    uint8
	HasMediaUnit bool
}

// The launcher's places, in top bar order (Action.Place).
const (
	PlaceGames    = "games"
	PlaceSystems  = "systems"
	PlaceCatalog  = "catalog"
	PlaceSettings = "settings"
)

// ActionKind names a launcher request.
type ActionKind uint8

const (
	ActionLaunch ActionKind = iota + 1
	ActionOpenRoom
	ActionBack
	ActionStop
	ActionOpenTape
	ActionResumeSession
	ActionHome
	// ActionPlace opens one of the launcher's places (Place).
	ActionPlace
	ActionHardwareSetup
	ActionHardwareTapes
	ActionHardwareImportExpansion
	ActionHardwareMedia
	// ActionHardwareDisks opens a family's disk shelf: the disks made here
	// and the game disks with saved changes.
	ActionHardwareDisks
	ActionHardwareExpansions
	ActionFirmwareInfo
	// ActionHardwareAddDisk adds a disk to a game's set from a file, after
	// its last disk.
	ActionHardwareAddDisk
	// ActionChangeDisk puts one library medium, by ID and file name, in the
	// running machine's drive: the next disk of a set.
	ActionChangeDisk
	// ActionLaunchCartridge starts a scanned cartridge (GameID) on one
	// installed kit core (CoreID) that boots a cartridge image.
	ActionLaunchCartridge
	// ActionLaunchCore starts an installed kit core (PackageID) that no
	// library entry names, such as an arcade core; FamilyLabel names it.
	ActionLaunchCore
	// ActionGamesFolders opens Settings › Games folders on Systems.
	ActionGamesFolders
	// ActionCoreSettings opens Settings › Core settings on CoreID, with GameID
	// the title chosen on its page.
	ActionCoreSettings
)
