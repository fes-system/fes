package fogcast

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fes-system/fes/sources/software/appliance/blockprobe"
	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/appliancedata"
	"github.com/fes-system/fes/sources/software/internal/atomicwrite"
	"github.com/fes-system/fes/sources/software/internal/kitquiet"
	"github.com/fes-system/fes/sources/software/systems"
	"github.com/fes-system/fes/sources/software/protocol"
)

// A games place is a folder the player gave FES once: a drive, a share or a
// folder on one, with any number of systems in it. FES lists it, matches its
// folders to systems (systems.MatchFolders) and keeps the library's games
// folders in step: a folder that appears is added, and one that is gone goes.
// The library, its scan and game starts know only those games folders.
//
// A games folder that the player added or changed stays as it is, and one
// that the player removed is not added again.
//
// Places are kept in files of their own beside the catalog, not in the
// config: an older host reads the config, and keeps the games folders.

const (
	// kitGamesPlacesDir is on FESDATA3 beside the shares and drives.
	kitGamesPlacesDir = "/run/fogcast/fesdata3/games-places"
	gamesPlacesFile   = "places.json"
	gamesPlacesIndex  = "index.json"
	// gamesPlacesBIOS holds the BIOS folders the player chose. It is a file
	// of its own because older software rewrites places.json with only the
	// fields it knows, which would drop them.
	gamesPlacesBIOS = "bios.json"
)

// Matched folders are added while a place is being listed: first after
// placeFirstMatch, then at intervals that double up to placeMatchLimit. A
// place that could not be read is tried again after placeRetry, and then at
// intervals that double up to placeRetryLimit.
var (
	placeFirstMatch = time.Second
	placeMatchLimit = 15 * time.Second
	placeRetry      = 10 * time.Second
	placeRetryLimit = 30 * time.Minute
)

var (
	ErrGamesPlace        = errors.New("a games place must be a whole path to a folder that FES can open")
	ErrUnknownGamesPlace = errors.New("that is not one of the games places")
	ErrUnknownBIOSFolder = errors.New("that is not one of the BIOS folders you chose")
	ErrFixedGamesPlace   = errors.New("the card's own games folder always stays")
	ErrGamesSystem       = errors.New("FES finds no games folders for that system")
	ErrNoGamesPlaces     = errors.New("this host keeps no games places")
)

// GamesPlaces is GET /api/v1/library/places.
type GamesPlaces struct {
	Places []GamesPlace `json:"places"`
	// Offers are folders that hold several of the player's own games folders
	// and are in no place yet.
	Offers []string `json:"offers"`
	// Chosen are the systems for which the player picks every folder: FES
	// adds none for them.
	Chosen []protocol.System `json:"chosen"`
}

// GamesPlace is one games place and what FES found in it.
type GamesPlace struct {
	Path string `json:"path"`
	// Fixed is set for the card's own games folder, which can't be removed.
	Fixed bool `json:"fixed,omitempty"`
	// State is "waiting", "listing", "ready", or "offline" while the place
	// can't be read. Its games stay in the library then.
	State string `json:"state"`
	// Error says why the place is offline.
	Error string `json:"error,omitempty"`
	// Files is how many files the listing has seen, or saw.
	Files    int                 `json:"files"`
	ListedAt *time.Time          `json:"listed_at,omitempty"`
	Systems  []GamesPlaceMatched `json:"systems"`
	// Left are the folders FES could not match, and NoCore those of systems
	// it has no core for.
	Left   []systems.LeftFolder   `json:"left"`
	NoCore []systems.NoCoreFolder `json:"no_core"`
}

// GamesPlaceMatched is one system's folder in a place. RootID is the
// library's games folder that has its games, or "" when the player removed
// it.
type GamesPlaceMatched struct {
	systems.MatchedFolder
	RootID string `json:"root_id"`
}

type placesState struct {
	Places []string `json:"places"`
	// Automatic are the games folders FES added by itself, by id.
	Automatic map[string]placedFolder `json:"automatic,omitempty"`
	// LeftOut are the folders the player took out of the library. One
	// without a system is left out for all of them.
	LeftOut []placedFolder `json:"left_out,omitempty"`
	// Chosen are the systems FES adds no folders for.
	Chosen []protocol.System `json:"chosen,omitempty"`
	// Adopted is set once a kit has made places of the games folders it had.
	Adopted bool `json:"adopted,omitempty"`
}

// biosState is bios.json.
type biosState struct {
	// Folders are the folders the player chose to hold BIOS files,
	// anywhere: FES reads each as a shared BIOS folder (shared_bios.go).
	Folders []string `json:"folders"`
}

type placedFolder struct {
	System protocol.System `json:"system"`
	Path   string          `json:"path"`
}

type listedPlace struct {
	Index    systems.FolderIndex `json:"index"`
	ListedAt time.Time           `json:"listed_at"`
}

type livePlace struct {
	state   string
	err     error
	files   int
	matches systems.FolderMatches
	due     time.Time
	retry   time.Duration
}

type gamesPlaces struct {
	service *Service
	dir     string
	fixed   string // the card's games folder on a kit, else ""
	quiet   func() bool
	// remote says whether path is on a share or USB drive that FES
	// remembers, and whether that is mounted now.
	remote func(path string) (remembered, mounted bool)

	mu     sync.Mutex
	state  placesState
	bios   biosState
	listed map[string]listedPlace
	live   map[string]*livePlace
	again  map[string]bool // asked for while it was being listed
	kick   chan struct{}
	stop   context.CancelFunc
	done   chan struct{}
}

// openGamesPlaces reads the places kept beside the catalog, or on a kit's
// data partition, where the card's games folder is one from the start.
func (s *Service) openGamesPlaces() error {
	dir, fixed := filepath.Join(s.storageDir, "games-places"), ""
	if s.kitHost {
		dir, fixed = kitGamesPlacesDir, appliancedata.DefaultLibraryFATRoot
	}
	var err error
	s.gamesPlaces, err = readGamesPlaces(s, dir, fixed)
	return err
}

// StartGamesPlaces begins listing the games places. A host that serves the
// library calls it once; a command that only reads the library does not.
func (s *Service) StartGamesPlaces(ctx context.Context) {
	if s.gamesPlaces != nil {
		s.gamesPlaces.start(ctx)
	}
}

func readGamesPlaces(s *Service, dir, fixed string) (*gamesPlaces, error) {
	p := &gamesPlaces{service: s, dir: dir, fixed: fixed, quiet: func() bool { return kitquiet.Job() != "" }, remote: s.rememberedRemote,
		listed: map[string]listedPlace{}, live: map[string]*livePlace{}, again: map[string]bool{}, kick: make(chan struct{}, 1)}
	if err := readStateFile(filepath.Join(dir, gamesPlacesFile), &p.state); err != nil {
		return nil, err
	}
	// The index can be read from the places again.
	if err := readPlacesFile(filepath.Join(dir, gamesPlacesIndex), &p.listed); err != nil || p.listed == nil {
		p.listed = map[string]listedPlace{}
	}
	if p.state.Automatic == nil {
		p.state.Automatic = map[string]placedFolder{}
	}
	if err := readStateFile(filepath.Join(dir, gamesPlacesBIOS), &p.bios); err != nil {
		return nil, err
	}
	return p, nil
}

// readStateFile reads places.json or bios.json. A file FES can read but not
// make sense of (another tool wrote it, or a write went wrong) is kept aside
// beside it and FES starts without it, since a player has no other way out:
// the places and folders are found again by the next scan.
func readStateFile[T any](path string, into *T) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err := json.Unmarshal(data, into); err != nil {
		var empty T
		*into = empty
		aside := path + ".unreadable-" + time.Now().UTC().Format("20060102T150405Z")
		if moveErr := os.Rename(path, aside); moveErr != nil {
			return fmt.Errorf("%s can't be read (%v) or set aside: %w", path, err, moveErr)
		}
		log.Printf("fogcast: %s can't be read (%v); kept as %s, starting without it", path, err, aside)
	}
	return nil
}

func readPlacesFile(path string, into any) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	return json.Unmarshal(data, into)
}

func (p *gamesPlaces) saveLocked() error { return p.writeFile(gamesPlacesFile, p.state) }

func (p *gamesPlaces) saveBIOSLocked() error { return p.writeFile(gamesPlacesBIOS, p.bios) }

func (p *gamesPlaces) saveIndexLocked() error { return p.writeFile(gamesPlacesIndex, p.listed) }

func (p *gamesPlaces) writeFile(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(p.dir, 0o700); err != nil {
		return err
	}
	return atomicwrite.WriteFile(filepath.Join(p.dir, name), append(data, '\n'), 0o600)
}

func (p *gamesPlaces) pathsLocked() []string {
	paths := make([]string, 0, len(p.state.Places)+1)
	if p.fixed != "" {
		paths = append(paths, p.fixed)
	}
	return append(paths, p.state.Places...)
}

func (p *gamesPlaces) liveLocked(path string) *livePlace {
	if p.live[path] == nil {
		p.live[path] = &livePlace{state: "waiting"}
	}
	return p.live[path]
}

func (p *gamesPlaces) start(ctx context.Context) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stop != nil {
		return
	}
	ctx, p.stop = context.WithCancel(ctx)
	done := make(chan struct{})
	p.done = done
	go func() {
		defer close(done)
		p.run(ctx)
	}()
}

// halt ends the listing, and wait returns once it has.
func (p *gamesPlaces) halt() {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stop != nil {
		p.stop()
	}
}

func (p *gamesPlaces) wait() {
	p.mu.Lock()
	done := p.done
	p.mu.Unlock()
	if done != nil {
		<-done
	}
}

func (p *gamesPlaces) run(ctx context.Context) {
	// What was listed before is matched at once: this version of FES may
	// know a system or a file type that the last one did not.
	sorter := gameFileSorter()
	p.mu.Lock()
	adopt := p.fixed != "" && !p.state.Adopted
	p.mu.Unlock()
	if adopt {
		roots := p.service.libraryRootsSnapshot()
		p.mu.Lock()
		_ = p.adoptLocked(roots)
		p.mu.Unlock()
	}
	p.moveBIOSPlaces(ctx)
	p.mu.Lock()
	paths := p.pathsLocked()
	p.mu.Unlock()
	for _, path := range paths {
		p.mu.Lock()
		listed, ok := p.listed[path]
		p.mu.Unlock()
		if !ok {
			continue
		}
		matches := sorter.MatchFolders(path, listed.Index)
		p.mu.Lock()
		live := p.liveLocked(path)
		live.files, live.matches = listed.Index.Files(), matches
		p.mu.Unlock()
		p.apply(ctx, path, matches, true, nil)
	}
	for ctx.Err() == nil {
		path, wait := p.next()
		if path != "" {
			p.list(ctx, path, sorter)
			continue
		}
		timer := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-p.kick:
		case <-timer.C:
		}
		timer.Stop()
	}
}

// next is a place to list now, or how long until one is due.
func (p *gamesPlaces) next() (string, time.Duration) {
	p.mu.Lock()
	defer p.mu.Unlock()
	wait := time.Hour
	for _, path := range p.pathsLocked() {
		live := p.liveLocked(path)
		if live.due.IsZero() && live.state != "waiting" {
			continue
		}
		left := time.Until(live.due)
		if left <= 0 {
			return path, 0
		}
		wait = min(wait, left)
	}
	return "", wait
}

// refresh lists every place again.
func (p *gamesPlaces) refresh() {
	p.mu.Lock()
	for _, path := range p.pathsLocked() {
		p.dueLocked(path)
	}
	p.mu.Unlock()
	p.wake()
}

// retryOffline lists the places that could not be read again now.
func (p *gamesPlaces) retryOffline() {
	p.mu.Lock()
	for _, path := range p.pathsLocked() {
		if live := p.liveLocked(path); live.state == "offline" {
			live.due = time.Now()
		}
	}
	p.mu.Unlock()
	p.wake()
}

func (p *gamesPlaces) dueLocked(path string) {
	live := p.liveLocked(path)
	if live.state == "listing" {
		p.again[path] = true
		return
	}
	live.state, live.due, live.retry = "waiting", time.Time{}, 0
}

func (p *gamesPlaces) wake() {
	select {
	case p.kick <- struct{}{}:
	default:
	}
}

func (p *gamesPlaces) waitQuiet(ctx context.Context) {
	for p.quiet() && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(5 * time.Second):
		}
	}
}

// list reads one place, matching its folders while it goes.
func (p *gamesPlaces) list(ctx context.Context, path string, sorter systems.FileSorter) {
	p.mu.Lock()
	live := p.liveLocked(path)
	live.state, live.files = "listing", 0
	delete(p.again, path)
	before := len(p.listed[path].Index.Folders)
	p.mu.Unlock()
	indexer := &systems.Indexer{Sorter: sorter, Before: p.waitQuiet, OnFiles: func(files int) {
		p.mu.Lock()
		live.files = files
		p.mu.Unlock()
	}}
	listing := make(chan systems.FolderIndex, 1)
	go func() { listing <- indexer.Index(ctx, path) }()
	every := placeFirstMatch
	timer := time.NewTimer(every)
	defer timer.Stop()
	var index systems.FolderIndex
	for running := true; running; {
		select {
		case index = <-listing:
			running = false
		case <-timer.C:
			matches := sorter.MatchFolders(path, indexer.Snapshot())
			if p.show(path, live, matches) {
				_ = p.apply(ctx, path, matches, false, nil)
			}
			every = min(2*every, placeMatchLimit)
			timer.Reset(every)
		}
	}
	if ctx.Err() != nil {
		return
	}
	// A place that held folders and is empty now is a disk that is not there.
	complete := index.Complete && (len(index.Folders) > 1 || index.Files() > 0 || before <= 1)
	matches := sorter.MatchFolders(path, index)
	p.mu.Lock()
	if p.live[path] != live {
		p.mu.Unlock()
		return // The player removed it meanwhile.
	}
	if complete {
		p.listed[path] = listedPlace{Index: index, ListedAt: time.Now().UTC()}
		_ = p.saveIndexLocked()
		live.files, live.matches = index.Files(), matches
		p.mu.Unlock()
		_ = p.apply(ctx, path, matches, true, func(folder placedFolder) bool {
			rel, err := filepath.Rel(path, folder.Path)
			return err == nil && sorter.Holds(index, filepath.ToSlash(rel), folder.System)
		})
		p.mu.Lock()
		// Ready says that the folders are in the library, so only now.
		live.state, live.err, live.due, live.retry = "ready", nil, time.Time{}, 0
	} else {
		live.state, live.err = "offline", indexer.Err()
		// Keep showing the last whole listing, or without one, this one.
		live.files, live.matches = index.Files(), matches
		if listed, ok := p.listed[path]; ok {
			live.files, live.matches = listed.Index.Files(), sorter.MatchFolders(path, listed.Index)
		}
		live.retry = min(max(2*live.retry, placeRetry), placeRetryLimit)
		live.due = time.Now().Add(live.retry)
	}
	if p.again[path] {
		delete(p.again, path)
		if p.live[path] == live {
			p.dueLocked(path)
		}
	}
	p.mu.Unlock()
}

// show puts what a listing has found so far in the place's status.
func (p *gamesPlaces) show(path string, live *livePlace, matches systems.FolderMatches) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.live[path] != live {
		return false
	}
	live.matches = matches
	return true
}

// apply adds the matched folders to the library's games folders. When the
// place was read to the end (whole), a folder that FES added for one system
// goes if it is now another's by name. With holds, which tells whether a
// folder still has games, folders FES added that have none left go too.
func (p *gamesPlaces) apply(ctx context.Context, place string, matches systems.FolderMatches, whole bool, holds func(placedFolder) bool) error {
	return p.service.changeLibraryRoots(ctx, func(roots []catalog.Root) ([]catalog.Root, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		if !slices.Contains(p.pathsLocked(), place) {
			return roots, nil
		}
		roots = slices.Clone(roots)
		if whole {
			roots = slices.DeleteFunc(roots, func(root catalog.Root) bool {
				folder := placedFolder{root.System, root.Path}
				return p.state.Automatic[root.ID] == folder && p.placeOfLocked(root.Path) == place && renamed(place, matches, folder)
			})
		}
		if holds != nil {
			roots = slices.DeleteFunc(roots, func(root catalog.Root) bool {
				folder := placedFolder{root.System, root.Path}
				return p.state.Automatic[root.ID] == folder && p.placeOfLocked(root.Path) == place && !holds(folder)
			})
		}
		for _, match := range matches.Systems {
			folder := placedFolder{match.System, filepath.Join(place, filepath.FromSlash(match.Path))}
			if p.placeOfLocked(folder.Path) != place || p.coveredLocked(roots, folder, match.Loose) != "" || p.leftOutLocked(folder) || slices.Contains(p.state.Chosen, folder.System) {
				continue
			}
			roots = assignLibraryRootIDs(append(roots, catalog.Root{System: folder.System, Path: folder.Path}))
			p.state.Automatic[roots[len(roots)-1].ID] = folder
		}
		for id, folder := range p.state.Automatic {
			if !slices.Contains(roots, catalog.Root{ID: id, System: folder.System, Path: folder.Path}) {
				delete(p.state.Automatic, id)
			}
		}
		// Before the config: a games folder FES forgot it added would stay
		// for good.
		return roots, p.saveLocked()
	})
}

// renamed reports whether folder is no longer a match in the place, but is, or
// is in, a folder named for another system. An older FES that didn't know a
// file type of the named system could take the folder for the system that did.
func renamed(place string, matches systems.FolderMatches, folder placedFolder) bool {
	other := false
	for _, match := range matches.Systems {
		path := filepath.Join(place, filepath.FromSlash(match.Path))
		if match.System == folder.System && path == folder.Path {
			return false
		}
		other = other || !match.Loose && match.System != folder.System && (path == folder.Path || insideFolder(path, folder.Path))
	}
	return other
}

// placeOfLocked is the innermost place that path is in.
func (p *gamesPlaces) placeOfLocked(path string) string {
	place := ""
	for _, candidate := range p.pathsLocked() {
		if len(candidate) > len(place) && insideFolder(candidate, path) {
			place = candidate
		}
	}
	return place
}

// coveredLocked is the id of the games folder that has folder's games
// already: the same folder, one around it for the same system, or for a
// folder matched by its files alone, one the player chose for all of it.
func (p *gamesPlaces) coveredLocked(roots []catalog.Root, folder placedFolder, loose bool) string {
	for _, root := range roots {
		_, automatic := p.state.Automatic[root.ID]
		if root.Path == folder.Path || insideFolder(root.Path, folder.Path) && (root.System == folder.System || loose && !automatic) {
			return root.ID
		}
	}
	return ""
}

func (p *gamesPlaces) leftOutLocked(folder placedFolder) bool {
	return slices.ContainsFunc(p.state.LeftOut, func(out placedFolder) bool {
		return (out.System == "" || out.System == folder.System) && insideFolder(out.Path, folder.Path)
	})
}

// rootsChanged notes what the player changed in the library's games folders:
// a folder FES added and the player took out stays out, and one the player
// chose is no longer left out.
func (p *gamesPlaces) rootsChanged(previous, next []catalog.Root) {
	p.mu.Lock()
	defer p.mu.Unlock()
	changed := false
	for _, root := range previous {
		folder := placedFolder{root.System, root.Path}
		if p.state.Automatic[root.ID] != folder || slices.Contains(next, root) {
			continue
		}
		delete(p.state.Automatic, root.ID)
		p.state.LeftOut = append(p.state.LeftOut, folder)
		changed = true
	}
	kept := slices.DeleteFunc(slices.Clone(p.state.LeftOut), func(out placedFolder) bool {
		return slices.ContainsFunc(next, func(root catalog.Root) bool {
			return (out.System == "" || out.System == root.System) && out.Path == root.Path
		})
	})
	if len(kept) != len(p.state.LeftOut) {
		p.state.LeftOut, changed = kept, true
	}
	if changed {
		_ = p.saveLocked()
	}
}

// away reports whether err, from a look at path, comes from a remembered
// share or drive that is gone for now. The folder is read once it is back.
func (p *gamesPlaces) away(path string, err error) bool {
	remembered, mounted := p.remote(path)
	if !remembered || errors.Is(err, fs.ErrPermission) || errors.Is(err, syscall.ENOTDIR) {
		return false
	}
	return !mounted || !errors.Is(err, fs.ErrNotExist)
}

// rememberedRemote says whether path is on a network share or USB drive the
// player chose, and whether that is mounted now.
func (s *Service) rememberedRemote(path string) (remembered, mounted bool) {
	if s.networkShares != nil {
		for _, share := range s.networkShares.List() {
			if insideFolder(share.Path, path) {
				return true, share.Mounted
			}
		}
	}
	if s.usbGames != nil {
		for _, drive := range s.usbGames.List() {
			if drive.Games && insideFolder(filepath.Join(catalog.USBGamesMountDir, drive.ID), path) {
				return true, drive.Mounted
			}
		}
	}
	return false, false
}

// firstListing reports whether a place is being listed that never was to the
// end, and the files found there so far.
func (p *gamesPlaces) firstListing() (listing bool, files int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, path := range p.pathsLocked() {
		if _, listed := p.listed[path]; !listed && p.liveLocked(path).state == "listing" {
			listing = true
			files += p.live[path].files
		}
	}
	return listing, files
}

// scan lists one place again.
func (p *gamesPlaces) scan(path string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Contains(p.pathsLocked(), path) {
		return ErrUnknownGamesPlace
	}
	p.dueLocked(path)
	p.wake()
	return nil
}

// ignore leaves a folder in a place out for every system.
func (p *gamesPlaces) ignore(path string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	folder := placedFolder{Path: path}
	if p.placeOfLocked(path) == "" {
		return ErrGamesPlace
	}
	if p.leftOutLocked(folder) {
		return nil
	}
	p.state.LeftOut = append(p.state.LeftOut, folder)
	return p.saveLocked()
}

// setAutomatic says whether FES adds the folders it finds for a system. When
// it no longer does, the ones it added stay, as the player's own.
func (p *gamesPlaces) setAutomatic(ctx context.Context, system protocol.System, automatic bool) error {
	p.mu.Lock()
	p.state.Chosen = slices.DeleteFunc(slices.Clone(p.state.Chosen), func(chosen protocol.System) bool { return chosen == system })
	if automatic {
		p.state.LeftOut = slices.DeleteFunc(slices.Clone(p.state.LeftOut), func(out placedFolder) bool { return out.System == system })
	} else {
		p.state.Chosen = append(p.state.Chosen, system)
		for id, folder := range p.state.Automatic {
			if folder.System == system {
				delete(p.state.Automatic, id)
			}
		}
	}
	err := p.saveLocked()
	found := map[string]systems.FolderMatches{}
	for _, path := range p.pathsLocked() {
		found[path] = p.liveLocked(path).matches
	}
	p.mu.Unlock()
	if err == nil && automatic {
		for path, matches := range found {
			err = errors.Join(err, p.apply(ctx, path, matches, false, nil))
		}
	}
	return err
}

func (p *gamesPlaces) add(path string) error {
	clean := filepath.Clean(strings.TrimSpace(path))
	if !filepath.IsAbs(clean) || clean == filepath.Dir(clean) || blockprobe.Skips(clean) {
		return ErrGamesPlace
	}
	if info, err := os.Stat(clean); err != nil && !p.away(clean, err) || err == nil && !info.IsDir() {
		return ErrGamesPlace
	}
	// A folder named BIOS holds BIOS files, not games: picked as games, it
	// becomes a BIOS folder.
	if systems.IsBIOSFolderName(filepath.Base(clean)) {
		return p.chooseBIOS(clean)
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	defer p.wake()
	previous := p.state
	// Picking the folder again brings back what was taken out of it.
	p.state.LeftOut = slices.DeleteFunc(slices.Clone(p.state.LeftOut), func(out placedFolder) bool { return insideFolder(clean, out.Path) })
	if place := p.placeOfLocked(clean); place != "" {
		clean = place
	} else {
		// A place around others takes them over.
		p.state.Places = slices.DeleteFunc(slices.Clone(p.state.Places), func(other string) bool { return insideFolder(clean, other) })
		p.state.Places = append(p.state.Places, clean)
	}
	if err := p.saveLocked(); err != nil {
		p.state = previous
		return err
	}
	p.forgetLocked()
	p.dueLocked(clean)
	return nil
}

func (p *gamesPlaces) remove(ctx context.Context, path string) error {
	clean := filepath.Clean(strings.TrimSpace(path))
	if clean == p.fixed {
		return ErrFixedGamesPlace
	}
	p.mu.Lock()
	if !slices.Contains(p.state.Places, clean) {
		p.mu.Unlock()
		return ErrUnknownGamesPlace
	}
	p.mu.Unlock()
	return p.service.changeLibraryRoots(ctx, func(roots []catalog.Root) ([]catalog.Root, error) {
		p.mu.Lock()
		defer p.mu.Unlock()
		p.state.Places = slices.DeleteFunc(slices.Clone(p.state.Places), func(place string) bool { return place == clean })
		gone := func(path string) bool { return insideFolder(clean, path) && p.placeOfLocked(path) == "" }
		roots = slices.DeleteFunc(slices.Clone(roots), func(root catalog.Root) bool {
			_, automatic := p.state.Automatic[root.ID]
			if automatic && gone(root.Path) {
				delete(p.state.Automatic, root.ID)
				return true
			}
			return false
		})
		p.state.LeftOut = slices.DeleteFunc(slices.Clone(p.state.LeftOut), func(out placedFolder) bool { return gone(out.Path) })
		p.forgetLocked()
		return roots, p.saveLocked()
	})
}

// forgetLocked drops what is known of folders that are no places any more.
func (p *gamesPlaces) forgetLocked() {
	paths := p.pathsLocked()
	for path := range p.live {
		if !slices.Contains(paths, path) {
			delete(p.live, path)
		}
	}
	for path := range p.listed {
		if !slices.Contains(paths, path) {
			delete(p.listed, path)
			_ = p.saveIndexLocked()
		}
	}
}

func (p *gamesPlaces) status(roots []catalog.Root) GamesPlaces {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := GamesPlaces{Places: []GamesPlace{}, Offers: []string{}, Chosen: append([]protocol.System{}, p.state.Chosen...)}
	for _, path := range p.pathsLocked() {
		live := p.liveLocked(path)
		place := GamesPlace{Path: path, Fixed: path == p.fixed, State: live.state, Files: live.files,
			Systems: []GamesPlaceMatched{}, Left: []systems.LeftFolder{}, NoCore: append([]systems.NoCoreFolder{}, live.matches.NoCore...)}
		if live.state == "offline" && live.err != nil {
			place.Error = live.err.Error()
		}
		if listed, ok := p.listed[path]; ok {
			at := listed.ListedAt
			place.ListedAt = &at
		}
		for _, match := range live.matches.Systems {
			folder := placedFolder{match.System, filepath.Join(path, filepath.FromSlash(match.Path))}
			place.Systems = append(place.Systems, GamesPlaceMatched{MatchedFolder: match, RootID: p.coveredLocked(roots, folder, match.Loose)})
		}
		for _, left := range live.matches.Left {
			folder := placedFolder{Path: filepath.Join(path, filepath.FromSlash(left.Path))}
			// Not one the player ignores, or gave a system.
			if !p.leftOutLocked(folder) && !slices.ContainsFunc(roots, func(root catalog.Root) bool { return root.Path == folder.Path }) {
				place.Left = append(place.Left, left)
			}
		}
		out.Places = append(out.Places, place)
	}
	out.Offers = append(out.Offers, p.offersLocked(roots)...)
	return out
}

// offersLocked are the folders that hold several of the games folders in
// roots and are in no place yet.
func (p *gamesPlaces) offersLocked(roots []catalog.Root) []string {
	var offers []string
	above := map[string]int{}
	for _, root := range roots {
		up := filepath.Dir(root.Path)
		if p.placeOfLocked(root.Path) != "" || up == filepath.Dir(up) || up == catalog.NetworkShareMountDir || up == catalog.USBGamesMountDir {
			continue
		}
		if above[up]++; above[up] == 2 {
			offers = append(offers, up)
		}
	}
	return offers
}

// adoptLocked makes places of the folders that the games folders of an FES
// without places sit in. Its setup sorted the folder the player picked and
// kept only the games folders found that day. It is done once, so that a
// place the player removes stays removed.
func (p *gamesPlaces) adoptLocked(roots []catalog.Root) error {
	p.state.Adopted = true
	if len(p.state.Places) != 0 {
		return p.saveLocked()
	}
	offers := p.offersLocked(roots)
	p.state.Places = slices.DeleteFunc(slices.Clone(offers), func(path string) bool {
		return slices.ContainsFunc(offers, func(other string) bool { return other != path && insideFolder(other, path) })
	})
	return p.saveLocked()
}

// changeLibraryRoots changes the library's games folders as change says, on
// FES's own behalf, and scans what changed in the background.
func (s *Service) changeLibraryRoots(ctx context.Context, change func([]catalog.Root) ([]catalog.Root, error)) error {
	release, err := s.acquireLibrarySettings(ctx)
	if err != nil {
		return err
	}
	defer release()
	s.targetMu.Lock()
	s.libraryMu.Lock()
	next := s.librarySettingsSnapshot()
	previous := next.Libraries
	next.Libraries, err = change(previous)
	changed := false
	if err == nil && !sameLibraryRoots(previous, next.Libraries) {
		changed, err = s.setLibrarySettingsLocked(next)
	}
	scope := changedLibraryRoots(previous, s.roots)
	s.libraryMu.Unlock()
	s.targetMu.Unlock()
	if err != nil || !changed {
		return err
	}
	_, err = s.startLibraryScan(context.WithoutCancel(ctx), scope)
	return err
}

// ListGamesPlaces returns the games places and what is in them.
func (s *Service) ListGamesPlaces() (GamesPlaces, error) {
	if s.gamesPlaces == nil {
		return GamesPlaces{}, ErrNoGamesPlaces
	}
	return s.gamesPlaces.status(s.libraryRootsSnapshot()), nil
}

// AddGamesPlace makes a folder a games place and starts listing it. A folder
// inside a place lists that place again.
func (s *Service) AddGamesPlace(path string) (GamesPlaces, error) {
	if s.gamesPlaces == nil {
		return GamesPlaces{}, ErrNoGamesPlaces
	}
	if err := s.gamesPlaces.add(path); err != nil {
		return GamesPlaces{}, err
	}
	return s.ListGamesPlaces()
}

// RemoveGamesPlace forgets a place, and takes the games folders FES added
// from it out of the library. The player's own stay.
func (s *Service) RemoveGamesPlace(ctx context.Context, path string) error {
	if s.gamesPlaces == nil {
		return ErrNoGamesPlaces
	}
	return s.gamesPlaces.remove(ctx, path)
}

// ScanGamesPlace lists one place again and scans the games folders in it.
func (s *Service) ScanGamesPlace(ctx context.Context, path string) error {
	if s.gamesPlaces == nil {
		return ErrNoGamesPlaces
	}
	if err := s.gamesPlaces.scan(path); err != nil {
		return err
	}
	var scope libraryScanScope
	for _, root := range s.libraryRootsSnapshot() {
		if insideFolder(path, root.Path) {
			scope.rootIDs = append(scope.rootIDs, root.ID)
		}
	}
	if scope.empty() {
		return nil
	}
	_, err := s.startLibraryScan(ctx, scope)
	return err
}

// IgnoreGamesFolder leaves a folder in a games place out: FES neither lists
// it as not sorted nor adds it for a system.
func (s *Service) IgnoreGamesFolder(path string) error {
	if s.gamesPlaces == nil {
		return ErrNoGamesPlaces
	}
	return s.gamesPlaces.ignore(filepath.Clean(path))
}

// SetGamesFoldersAutomatic says whether FES adds the folders it finds for a
// system by itself, or the player picks every one.
func (s *Service) SetGamesFoldersAutomatic(ctx context.Context, system protocol.System, automatic bool) error {
	if s.gamesPlaces == nil {
		return ErrNoGamesPlaces
	}
	if !slices.Contains(systems.SuggestionSystems(), system) {
		return ErrGamesSystem
	}
	return s.gamesPlaces.setAutomatic(ctx, system, automatic)
}

func gameFileSorter() systems.FileSorter {
	order, exts := gameFileTypes()
	return systems.NewFileSorter(order, exts)
}

// chooseBIOS keeps path as a BIOS folder the player chose.
func (p *gamesPlaces) chooseBIOS(path string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if slices.Contains(p.bios.Folders, path) {
		return nil
	}
	previous := p.bios
	p.bios.Folders = append(slices.Clone(p.bios.Folders), path)
	if err := p.saveBIOSLocked(); err != nil {
		p.bios = previous
		return err
	}
	return nil
}

// forgetBIOS drops a BIOS folder the player chose.
func (p *gamesPlaces) forgetBIOS(path string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if !slices.Contains(p.bios.Folders, path) {
		return ErrUnknownBIOSFolder
	}
	previous := p.bios
	p.bios.Folders = slices.DeleteFunc(slices.Clone(p.bios.Folders), func(have string) bool { return have == path })
	if err := p.saveBIOSLocked(); err != nil {
		p.bios = previous
		return err
	}
	return nil
}

// moveBIOSPlaces makes a BIOS folder of each place named BIOS, which a
// player picked as games before such a pick counted as a BIOS folder, and
// takes the games folders FES added from it (Kickstart and MAME zips) out of
// the library.
func (p *gamesPlaces) moveBIOSPlaces(ctx context.Context) {
	p.mu.Lock()
	var move []string
	for _, place := range p.state.Places {
		if place != p.fixed && systems.IsBIOSFolderName(filepath.Base(place)) {
			move = append(move, place)
		}
	}
	p.mu.Unlock()
	for _, place := range move {
		if p.chooseBIOS(place) == nil {
			_ = p.remove(ctx, place)
		}
	}
}

// chosenBIOS are the BIOS folders the player chose.
func (p *gamesPlaces) chosenBIOS() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return slices.Clone(p.bios.Folders)
}
