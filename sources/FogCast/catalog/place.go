package catalog

import (
	"path/filepath"
	"strings"
)

// A kit mounts games places that are not its card here, read-only: network
// shares and USB games drives, each in its own folder.
const (
	NetworkShareMountDir = "/run/fogcast/shares"
	USBGamesMountDir     = "/run/fogcast/usb"
)

// OnNetworkShare reports whether path is inside the network share mounts.
func OnNetworkShare(path string) bool { return inFolder(NetworkShareMountDir, path) }

// OnUSBDrive reports whether path is inside the USB games drive mounts.
func OnUSBDrive(path string) bool { return inFolder(USBGamesMountDir, path) }

func inFolder(dir, path string) bool {
	clean := filepath.Clean(path)
	return clean == dir || strings.HasPrefix(clean, dir+string(filepath.Separator))
}

// playableFirstSQL and nearFirstSQL rank the releases of one game around
// what the player prefers: a release that can start comes before any that
// can't (a share whose server is off, a deleted file), and of two copies of
// one release the one on the kit comes before the one on a network share. A share's game with a copy on
// the card counts as on the kit.
const (
	playableFirstSQL = "(" + onlineSQL + " AND g.source_state = '" + string(SourceStateAvailable) + "') DESC"
	nearFirstSQL     = "(l.root LIKE '" + NetworkShareMountDir + "/%' AND NOT " + currentCopySQL + ")"
)
