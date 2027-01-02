package fogcast

import (
	"context"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/appliancedata"
	"github.com/fes-system/fes/sources/software/systems"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Many people keep one BIOS folder for all systems beside their games
// folders (EmuHD/BIOS/PSX next to EmuHD/Games/PSX). The host reads it without
// any setting: it looks for a folder named BIOS beside every games folder,
// beside the Games folder that holds them, at the top of each network share
// and USB games drive, and on the card. A folder in it belongs to the system
// it is named for (systems.SortBIOSFolder), whichever place that system's
// games are in.

// biosAlso are systems whose BIOS files people keep in another system's
// folder: the Mega CD and the 32X are add-ons of the Mega Drive, and the CD32
// is an Amiga.
var biosAlso = map[protocol.System][]protocol.System{
	protocol.AmigaCD32Platform: {amigaSystem},
	protocol.MegaCDPlatform:    {protocol.SystemMegaDrive},
	protocol.Sega32XPlatform:   {protocol.MegaCDPlatform, protocol.SystemMegaDrive},
	protocol.PceCDPlatform:     {protocol.SystemPCE},
}

// biosPlaces is where BIOS files can be: roots are games folders, whose own
// BIOS folder is one system's, and tops the folders a shared BIOS folder may
// be in. files are folders that are a shared BIOS folder themselves.
type biosPlaces struct {
	roots []catalog.Root
	tops  []string
	files []string
}

// biosIndex is what biosPlaces hold.
type biosIndex struct {
	// folders are each system's BIOS folders, its games folders' own first.
	folders map[protocol.System][]string
	// shared are the shared BIOS folders. A file directly in one says
	// nothing about its system.
	shared []string
	// sizes are the sizes of the files in folders.
	sizes map[protocol.System][]int64
	// partial is set while the Amiga's files are still being read.
	partial bool
}

// sharedBIOSMaxAge is how long the listing of the shares' BIOS folders is
// used before they are read again, and sharedBIOSWait how long a caller waits
// for that: a share answers in milliseconds a file, or not for half a minute
// when its server is off.
const (
	sharedBIOSMaxAge = 30 * time.Second
	sharedBIOSWait   = 5 * time.Second
	// sharedBIOSLaunchWait is how long after the read began a game that found
	// no firmware waits for it before the player is asked for a file.
	sharedBIOSLaunchWait = 30 * time.Second
)

// shareBIOSCache keeps the BIOS folders on network shares, read in the
// background. The card and USB drives are read at every use.
type shareBIOSCache struct {
	mu      sync.Mutex
	key     string
	at      time.Time
	index   biosIndex
	reading chan struct{} // closed when the read under way ends
	began   time.Time     // when it began
	// first is what that read has found so far, for the places firstKey:
	// every system but the Amiga, whose files are read whole.
	first    biosIndex
	firstKey string
}

// biosPlaces are the places on the card and USB drives, and those on
// network shares.
func (s *Service) biosPlaces() (near, far biosPlaces) {
	addTop := func(dir string) {
		places := &near
		if catalog.OnNetworkShare(dir) {
			places = &far
		}
		if dir = filepath.Clean(dir); !slices.Contains(places.tops, dir) {
			places.tops = append(places.tops, dir)
		}
	}
	addFile := func(dir string) {
		places := &near
		if catalog.OnNetworkShare(dir) {
			places = &far
		}
		if dir = filepath.Clean(dir); !slices.Contains(places.files, dir) {
			places.files = append(places.files, dir)
		}
	}
	// The top of each share and drive, and the card's: climbing from a games
	// folder stops there.
	var stops []string
	if s.kitHost {
		stops = append(stops, filepath.Dir(appliancedata.DefaultLibraryFATRoot))
	}
	if s.usbGames != nil {
		for _, drive := range s.usbGames.List() {
			if drive.Path != "" {
				stops = append(stops, filepath.Clean(drive.Path))
			}
		}
	}
	if s.networkShares != nil {
		for _, share := range s.networkShares.List() {
			if share.Mounted {
				stops = append(stops, filepath.Clean(share.Path))
			}
		}
	}
	for _, root := range s.LibrarySettings().Libraries {
		if root.System == "" || !filepath.IsAbs(root.Path) {
			continue
		}
		places := &near
		if catalog.OnNetworkShare(root.Path) {
			places = &far
		}
		places.roots = append(places.roots, root)
		// A BIOS folder beside the games folder, or beside a folder above it
		// (Games/Nintendo/NES beside BIOS), up to the top of its share or
		// drive.
		dir := filepath.Clean(root.Path)
		for range biosClimb {
			parent := filepath.Dir(dir)
			if parent == dir || slices.Contains(stops, dir) {
				break
			}
			addTop(parent)
			dir = parent
		}
	}
	if s.kitHost {
		addTop(filepath.Dir(appliancedata.DefaultLibraryFATRoot))
		addTop(appliancedata.DefaultLibraryFATRoot)
	}
	for _, top := range stops {
		addTop(top)
	}
	if s.networkShares != nil {
		for _, share := range s.networkShares.List() {
			if share.Mounted && systems.IsBIOSFolderName(share.Name) {
				addFile(share.Path)
			}
		}
	}
	if s.gamesPlaces != nil {
		for _, dir := range s.gamesPlaces.chosenBIOS() {
			addFile(dir)
		}
	}
	return near, far
}

// biosClimb is how many folders above a games folder FES looks for a BIOS
// folder beside, short of the top of its share or drive.
const biosClimb = 3

func (p biosPlaces) empty() bool { return len(p.roots)+len(p.tops)+len(p.files) == 0 }

func (p biosPlaces) key() string {
	var b strings.Builder
	for _, root := range p.roots {
		b.WriteString(string(root.System) + "\x00" + root.Path + "\n")
	}
	return b.String() + "\n" + strings.Join(p.tops, "\n") + "\n\n" + strings.Join(p.files, "\n")
}

// read lists the BIOS folders in p, and with sizes the sizes of their files.
func (p biosPlaces) read(sizes bool) biosIndex { return p.readInParts(sizes, nil) }

// wholeBIOSFiles are the systems whose files must be read whole to know what
// they are (amigaROMs). On a busy share that can take minutes.
var wholeBIOSFiles = []protocol.System{amigaSystem, protocol.AmigaCD32Platform}

// readInParts is read, which gives part what it has before it looks into the
// Amiga's files, so the other systems don't wait for those.
func (p biosPlaces) readInParts(sizes bool, part func(biosIndex)) biosIndex {
	index := biosIndex{folders: map[protocol.System][]string{}, sizes: map[protocol.System][]int64{}}
	for _, root := range p.roots {
		dir := filepath.Join(root.Path, catalog.BIOSFolder)
		if info, err := os.Stat(dir); err == nil && info.IsDir() {
			index.folders[root.System] = append(index.folders[root.System], dir)
		}
	}
	own := make(map[string]bool, len(p.roots))
	for _, root := range p.roots {
		own[filepath.Clean(root.Path)] = true
	}
	shared := slices.Clone(p.files)
	for _, top := range p.tops {
		if own[top] {
			continue // its BIOS folder is that one system's
		}
		entries, err := os.ReadDir(top)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() && systems.IsBIOSFolderName(entry.Name()) {
				shared = append(shared, filepath.Join(top, entry.Name()))
			}
		}
	}
	for _, dir := range shared {
		sorted, err := systems.SortBIOSFolder(dir, os.ReadDir)
		if err != nil {
			continue
		}
		index.shared = append(index.shared, dir)
		for system, folders := range sorted {
			index.folders[system] = append(index.folders[system], folders...)
		}
	}
	for _, dir := range index.shared {
		keepShareListing(dir)
	}
	for system, folders := range index.folders {
		if system == protocol.ArcadePlatform {
			continue // hundreds of MAME zips, looked up by name at launch
		}
		for _, dir := range folders {
			keepShareListing(dir)
		}
	}
	if !sizes {
		return index
	}
	for system, folders := range index.folders {
		if system == protocol.ArcadePlatform || slices.Contains(wholeBIOSFiles, system) {
			continue
		}
		for _, dir := range folders {
			index.sizes[system] = append(index.sizes[system], biosFileSizes(system, dir)...)
		}
	}
	if part != nil {
		some := biosIndex{folders: maps.Clone(index.folders), shared: index.shared, sizes: maps.Clone(index.sizes), partial: true}
		for _, system := range wholeBIOSFiles {
			delete(some.folders, system)
		}
		part(some)
	}
	for _, system := range wholeBIOSFiles {
		for _, dir := range index.folders[system] {
			index.sizes[system] = append(index.sizes[system], biosFileSizes(system, dir)...)
		}
	}
	return index
}

// keepShareListing reads dir for listBIOSDir when it is on a share, and looks
// inside the files the choice of a BIOS may ask about (biosImageOf keeps what
// it saw).
func keepShareListing(dir string) {
	if !catalog.OnNetworkShare(dir) {
		return
	}
	files := readBIOSDir(dir)
	shareBIOSListings.Store(dir, files)
	dreamcast, _ := protocol.SystemBIOSFor(protocol.DreamcastPlatform)
	for _, part := range dreamcast.Parts {
		for _, file := range systemSizedBIOSFiles(dreamcast.System, dir, part.Sizes) {
			biosImageOf(dreamcast.System, file)
		}
	}
	for _, system := range []protocol.System{protocol.PsxPlatform, protocol.MegaCDPlatform, protocol.PceCDPlatform} {
		spec, _ := protocol.SystemBIOSFor(system)
		for _, file := range files {
			if slices.Contains(spec.Parts[0].Sizes, file.size) {
				biosImageOf(system, file.path)
			}
		}
	}
}

// biosFile is a plain file in a BIOS folder, hidden ones left out.
type biosFile struct {
	path     string
	size     int64
	modified time.Time
}

// shareBIOSListings are the BIOS folders on network shares as the last read
// found them, by path. Choosing a BIOS uses only these, so a share that stops
// answering holds up nothing but the read in the background.
var shareBIOSListings sync.Map // string to []biosFile

// listBIOSDir lists dir's files by name.
func listBIOSDir(dir string) []biosFile {
	if catalog.OnNetworkShare(dir) {
		files, _ := shareBIOSListings.Load(dir)
		list, _ := files.([]biosFile)
		return list
	}
	return readBIOSDir(dir)
}

func readBIOSDir(dir string) []biosFile {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil
	}
	var out []biosFile
	for _, entry := range entries {
		if entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		if info, err := os.Stat(path); err == nil && info.Mode().IsRegular() {
			out = append(out, biosFile{path, info.Size(), info.ModTime()})
		}
	}
	return out
}

// statBIOSFile looks up one file. A share ignores the case of its name.
func statBIOSFile(path string) (biosFile, bool) {
	if dir := filepath.Dir(path); catalog.OnNetworkShare(dir) {
		files := listBIOSDir(dir)
		i := slices.IndexFunc(files, func(f biosFile) bool { return strings.EqualFold(f.path, path) })
		if i < 0 {
			return biosFile{}, false
		}
		return files[i], true
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return biosFile{}, false
	}
	return biosFile{path, info.Size(), info.ModTime()}, true
}

// biosFileSizes is the size of each file in dir, a BIOS folder of system.
func biosFileSizes(system protocol.System, dir string) []int64 {
	var out []int64
	for _, file := range listBIOSDir(dir) {
		out = append(out, file.size)
	}
	if system == protocol.DreamcastPlatform {
		for _, file := range listBIOSDir(dir) {
			out = append(out, zippedBIOSSizes(file)...)
		}
	}
	if system == amigaSystem || system == protocol.AmigaCD32Platform {
		// Kickstarts also count when they are zipped or stored twice.
		for _, rom := range amigaROMs(dir) {
			if knownAmigaROM(rom.sum) {
				out = append(out, rom.size)
			}
		}
	}
	return out
}

// shareBIOS is the BIOS folders in far, places on network shares. A listing
// older than sharedBIOSMaxAge is read again. With fresh the caller waits for
// that, until sharedBIOSWait after the read began, and then gets what the read
// has found so far: nothing when the shares don't answer, so a game on the
// card starts with its BIOS there while the server is off. Without fresh it
// waits only when there is no listing yet.
func (s *Service) shareBIOS(far biosPlaces, fresh bool) biosIndex {
	if far.empty() {
		return biosIndex{}
	}
	c := &s.shareBIOSFolders
	key := far.key()
	c.mu.Lock()
	known := c.key == key && !c.at.IsZero()
	if known && time.Since(c.at) < sharedBIOSMaxAge {
		defer c.mu.Unlock()
		return c.index
	}
	if c.reading == nil {
		done := make(chan struct{})
		c.reading, c.began = done, time.Now()
		go func() {
			index := far.readInParts(true, func(some biosIndex) {
				c.mu.Lock()
				c.first, c.firstKey = some, key
				c.mu.Unlock()
			})
			c.mu.Lock()
			c.key, c.at, c.index, c.reading = key, time.Now(), index, nil
			c.first, c.firstKey = biosIndex{}, ""
			c.mu.Unlock()
			close(done)
		}()
	}
	reading, began, old := c.reading, c.began, c.index
	c.mu.Unlock()
	if known && !fresh {
		return old
	}
	select {
	case <-reading:
		c.mu.Lock()
		read, index := c.key, c.index
		c.mu.Unlock()
		if read != key { // that read was for the folders as they were before
			return s.shareBIOS(far, fresh)
		}
		return index
	case <-time.After(sharedBIOSWait - time.Since(began)):
		c.mu.Lock()
		defer c.mu.Unlock()
		if c.firstKey == key {
			return c.first
		}
		return biosIndex{}
	}
}

// awaitShareBIOS waits for the read of the shares' BIOS folders that a caller
// of SystemBIOSFolders gave up on, and reports whether looking again can find
// more. A big BIOS folder on a slow share, or one that a scan reads too, takes
// longer than sharedBIOSWait.
func (s *Service) awaitShareBIOS(ctx context.Context) bool {
	c := &s.shareBIOSFolders
	c.mu.Lock()
	reading, began, read := c.reading, c.began, !c.at.IsZero()
	c.mu.Unlock()
	if reading == nil {
		return read // it may have ended just after the caller gave up
	}
	select {
	case <-reading:
		return true
	case <-ctx.Done():
	case <-time.After(sharedBIOSLaunchWait - time.Since(began)):
	}
	return false
}

// SystemBIOSFolders are the folders that hold system's BIOS files: those on
// the card and USB drives first, then those on network shares; in each, the
// BIOS folders of the system's games folders before the shared ones.
func (s *Service) SystemBIOSFolders(system protocol.System) []string {
	return s.biosLookup().folders(system)
}

// biosLookup is the BIOS folders found at one time: those on the card and USB
// drives, then those on network shares.
type biosLookup []biosIndex

// biosLookup is what a launch looks in. It waits for shares (shareBIOS).
func (s *Service) biosLookup() biosLookup {
	near, far := s.biosPlaces()
	return biosLookup{near.read(false), s.shareBIOS(far, true)}
}

func (l biosLookup) folders(system protocol.System) []string {
	var out []string
	for _, index := range l {
		for _, owner := range append([]protocol.System{system}, biosAlso[system]...) {
			for _, dir := range index.folders[owner] {
				if !slices.Contains(out, dir) {
					out = append(out, dir)
				}
			}
		}
	}
	return out
}

// shared are the shared BIOS folders themselves, for files that lie in one
// directly.
func (l biosLookup) shared() []string {
	var out []string
	for _, index := range l {
		out = append(out, index.shared...)
	}
	return out
}

// sharedBIOSRoots are the shared BIOS folders themselves, for files that lie
// in one directly.
func (s *Service) sharedBIOSRoots() []string {
	return s.biosLookup().shared()
}

// SystemBIOSFileSizes is the size of each file in each system's BIOS
// folders, by system: what a package's firmware can be taken from at launch
// (kitHostFolderFirmware takes a file of exactly the firmware's size). The
// menu compares it with an installed package's firmware size, so it says
// "Ready" rather than "needs your firmware" when the file is already there.
func (s *Service) SystemBIOSFileSizes() map[protocol.System][]int64 {
	near, far := s.biosPlaces()
	card, shares := near.read(true), s.shareBIOS(far, false)
	out := card.sizes
	for system, sizes := range shares.sizes {
		out[system] = append(out[system], sizes...)
	}
	// A CD32's two ROMs count as one, also when they lie in different folders.
	var cd32 []string
	for _, index := range []biosIndex{card, shares} {
		cd32 = append(append(cd32, index.folders[protocol.AmigaCD32Platform]...), index.folders[amigaSystem]...)
	}
	if len(amigaFirmware([]string{firmwareCD32}, cd32, amigaCD32FirmwareBytes)) > 0 {
		out[protocol.AmigaCD32Platform] = append(out[protocol.AmigaCD32Platform], amigaCD32FirmwareBytes)
	}
	for system := range out {
		slices.Sort(out[system])
		out[system] = slices.Compact(out[system])
	}
	return out
}
