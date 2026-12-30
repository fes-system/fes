package fogcast

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/fes-system/fes/sources/software/catalog"
	"github.com/fes-system/fes/sources/software/internal/appliancedata"
	"github.com/fes-system/fes/sources/software/protocol"
)

// A favourite on a network share is also kept on the card, so it starts at
// card speed and while the share is off. The copy is no second game: the
// catalog row stays the share's, with its saves and history, and gameSource
// reads the copy in its place. A copy goes when its game stops being a
// favourite. Nothing on a share is ever changed.

// kitFavoriteCopiesDir holds a folder of files for each copied game, and the
// setting. The leading dot keeps the library scan out.
const kitFavoriteCopiesDir = appliancedata.DefaultLibraryFATRoot + "/.favorites"

const (
	favoriteCopiesSettings = "settings.json"
	// favoriteCopyTemp starts the name of a copy that is not complete.
	favoriteCopyTemp = ".copying-"
	// favoriteCopiesRetry is how often copies that failed are tried again,
	// besides after each scan and favourite.
	favoriteCopiesRetry = 5 * time.Minute
	// favoriteCopiesReserve stays free on the card. Copies are made without
	// anyone asking, so they leave more room than an upload does: a software
	// update needs its download, and a copy of the catalog plus 64 MiB
	// (platform/internal/kitsoftware), on the same partition.
	favoriteCopiesReserve = 1 << 30
)

// Why a favourite on a share has no copy yet.
const (
	FavoriteCopyReady   = "ready"
	FavoriteCopyCopying = "copying"
	FavoriteCopyWaiting = "waiting"
	FavoriteCopyNoSpace = "no_space"
	FavoriteCopyFailed  = "failed"
)

// FavoriteCopyProblem is a favourite that could not be copied.
type FavoriteCopyProblem struct {
	GameID string `json:"game_id"`
	Title  string `json:"title"`
	Reason string `json:"reason"`
}

// FavoriteCopies is GET /api/v1/library/favorite-copies.
type FavoriteCopies struct {
	Enabled bool `json:"enabled"`
	// Games are on the card, Bytes in all.
	Games int   `json:"games"`
	Bytes int64 `json:"bytes"`
	// Copying is the copy being made now, if any.
	Copying  *DiscProgress         `json:"copying,omitempty"`
	Problems []FavoriteCopyProblem `json:"problems"`
}

// FavoriteCopy is one game's copy: its state, "" for a game that gets none,
// and how much of a copy being made is done.
type FavoriteCopy struct {
	State   string
	Percent int
}

type localCopyCatalog interface {
	SetLocalCopy(context.Context, catalog.Game, []catalog.GameFile) error
	RemoveLocalCopy(context.Context, string) error
	LocalCopies(context.Context) ([]catalog.LocalCopy, error)
}

type favoriteCopies struct {
	service *Service
	catalog localCopyCatalog
	dir     string
	space   func(string) (int64, int64)
	onShare func(string) bool
	wake    chan struct{}
	stop    context.CancelFunc
	done    chan struct{}

	mu       sync.Mutex
	off      bool
	copying  *DiscProgress
	cancel   context.CancelFunc // stops the copy under way
	problems []FavoriteCopyProblem
	// ready has the games with a current copy, and the source file each was
	// made from: a scan can find a newer one before the copies are checked.
	ready map[string]copySource
}

type copySource struct{ size, modifiedNS int64 }

func copySourceOf(game catalog.Game) copySource {
	return copySource{game.Fingerprint.SourceSize, game.Fingerprint.ModifiedNS}
}

func (s *Service) startFavoriteCopies(dir string) {
	store, ok := s.catalog.(localCopyCatalog)
	if !ok || s.users == nil {
		return
	}
	c := newFavoriteCopies(s, store, dir)
	s.favoriteCopies = c
	ctx, cancel := context.WithCancel(context.Background())
	c.stop = cancel
	go c.run(ctx)
}

func newFavoriteCopies(s *Service, store localCopyCatalog, dir string) *favoriteCopies {
	c := &favoriteCopies{service: s, catalog: store, dir: dir, space: diskSpace, onShare: catalog.OnNetworkShare,
		wake: make(chan struct{}, 1), done: make(chan struct{}), ready: map[string]copySource{}}
	var saved struct {
		Off bool `json:"off"`
	}
	if data, err := os.ReadFile(filepath.Join(dir, favoriteCopiesSettings)); err == nil && json.Unmarshal(data, &saved) == nil {
		c.off = saved.Off
	}
	return c
}

func (c *favoriteCopies) run(ctx context.Context) {
	defer close(c.done)
	retry := time.NewTicker(favoriteCopiesRetry)
	defer retry.Stop()
	for {
		c.sync(ctx)
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
		case <-retry.C:
		}
	}
}

// look has the copies checked against the favourites soon.
func (c *favoriteCopies) look() {
	if c == nil {
		return
	}
	select {
	case c.wake <- struct{}{}:
	default:
	}
}

func (c *favoriteCopies) favoriteChanged(gameID string, favorite bool) {
	c.mu.Lock()
	if !favorite && c.copying != nil && c.copying.GameID == gameID {
		c.cancel()
	}
	c.mu.Unlock()
	c.look()
}

// gameDir is the folder of a game's copy. Its files keep the paths they have
// in their games folder.
func (c *favoriteCopies) gameDir(gameID string) string { return filepath.Join(c.dir, gameID) }

// sync removes the copies of games that are no favourites now, then makes the
// missing ones, one after another.
func (c *favoriteCopies) sync(ctx context.Context) {
	favorites, err := c.service.users.FavoriteIDs(ctx)
	if err != nil {
		return
	}
	copies, err := c.catalog.LocalCopies(ctx)
	if err != nil {
		return
	}
	keep, current, digests := map[string]bool{}, map[string]copySource{}, map[string]string{}
	changed := false
	for _, copy := range copies {
		if !slices.Contains(favorites, copy.GameID) || !isFolder(c.gameDir(copy.GameID)) {
			if c.catalog.RemoveLocalCopy(ctx, copy.GameID) != nil {
				return
			}
			changed = true
			continue
		}
		keep[copy.GameID] = true
		if copy.Current {
			current[copy.GameID], digests[copy.GameID] = copySource{copy.SourceSize, copy.ModifiedNS}, copy.Files
		}
	}
	// Whatever else lies here is a copy that was not finished, or one whose
	// game has left the library.
	entries, _ := os.ReadDir(c.dir)
	for _, entry := range entries {
		id, unfinished := strings.CutPrefix(entry.Name(), favoriteCopyTemp)
		if entry.IsDir() && protocol.ValidateGameID(id) == nil && (unfinished || !keep[id]) {
			_ = os.RemoveAll(filepath.Join(c.dir, entry.Name()))
		}
	}
	c.mu.Lock()
	c.ready = current
	off := c.off
	c.mu.Unlock()
	if changed {
		c.service.libraryChanged()
	}
	var problems []FavoriteCopyProblem
	report := func() {
		c.mu.Lock()
		c.problems = slices.Clone(problems)
		c.mu.Unlock()
	}
	defer report()
	games, err := c.service.catalog.GamesByIDs(ctx, favorites)
	if err != nil {
		return
	}
	for _, game := range games {
		root, ok := c.service.libraryRoot(game.LibraryID)
		if !ok || !c.onShare(root.Path) || game.State != catalog.SourceStateAvailable || !game.RootOnline {
			continue
		}
		if digest, copied := digests[game.ID]; copied {
			// Its own file is the one copied; a track or ZIP may not be.
			files, err := catalog.GameFiles(root, game)
			if err != nil || catalog.GameFilesDigest(files) == digest {
				continue
			}
			c.mu.Lock()
			delete(c.ready, game.ID)
			c.mu.Unlock()
			if c.catalog.RemoveLocalCopy(ctx, game.ID) != nil {
				return
			}
			c.service.libraryChanged()
		}
		if off {
			continue
		}
		err := c.copy(ctx, root, game)
		if ctx.Err() != nil {
			return
		}
		switch {
		case err == nil:
			c.mu.Lock()
			c.ready[game.ID] = copySourceOf(game)
			c.mu.Unlock()
			c.service.libraryChanged()
		case errors.Is(err, context.Canceled): // no favourite any more, or turned off
		case errors.Is(err, syscall.ENOSPC):
			problems = append(problems, FavoriteCopyProblem{game.ID, game.Title, FavoriteCopyNoSpace})
		default:
			problems = append(problems, FavoriteCopyProblem{game.ID, game.Title, FavoriteCopyFailed})
		}
		report()
	}
}

func isFolder(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.IsDir()
}

// copy copies game's files from root, a folder on a share, and records it.
func (c *favoriteCopies) copy(parent context.Context, root catalog.Root, game catalog.Game) (err error) {
	ctx, cancel := context.WithCancel(parent)
	defer cancel()
	c.mu.Lock()
	if c.off {
		c.mu.Unlock()
		return context.Canceled
	}
	c.cancel, c.copying = cancel, &DiscProgress{GameID: game.ID}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.cancel, c.copying = nil, nil
		c.mu.Unlock()
	}()
	files, err := catalog.GameFiles(root, game)
	if err != nil {
		return err
	}
	source, err := os.OpenRoot(root.Path)
	if err != nil {
		return err
	}
	defer source.Close()
	if (copySource{files[0].Size, files[0].ModifiedNS}) != copySourceOf(game) {
		return errors.New("the file has changed since the last scan")
	}
	total := int64(0)
	for _, file := range files {
		total += file.Size
	}
	if err := os.MkdirAll(c.dir, 0o755); err != nil {
		return err
	}
	// A copy of earlier files is of no use, and its room is needed.
	if err := c.catalog.RemoveLocalCopy(ctx, game.ID); err != nil {
		return err
	}
	if err := os.RemoveAll(c.gameDir(game.ID)); err != nil {
		return err
	}
	if free, size := c.space(c.dir); size > 0 && total > free-favoriteCopiesReserve {
		return syscall.ENOSPC
	}
	temp := filepath.Join(c.dir, favoriteCopyTemp+game.ID)
	if err := os.RemoveAll(temp); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(temp)
		}
	}()
	progress := func(done int64) {
		c.mu.Lock()
		c.copying = &DiscProgress{GameID: game.ID, DoneBytes: done, TotalBytes: total}
		c.mu.Unlock()
	}
	done := int64(0)
	progress(0)
	for _, file := range files {
		if err := copyShareFile(ctx, source, file, filepath.Join(temp, filepath.FromSlash(file.Name)), &done, progress); err != nil {
			return err
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := os.Rename(temp, c.gameDir(game.ID)); err != nil {
		return err
	}
	return c.catalog.SetLocalCopy(ctx, game, files)
}

func copyShareFile(ctx context.Context, source *os.Root, file catalog.GameFile, target string, done *int64, progress func(int64)) error {
	in, err := source.Open(file.Name)
	if err != nil {
		return err
	}
	defer in.Close()
	info, err := in.Stat()
	if err != nil {
		return err
	}
	if info.Size() != file.Size || info.ModTime().UnixNano() != file.ModifiedNS {
		return errors.New("the file has changed while it was copied")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	out, err := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	size := int64(0)
	buffer := make([]byte, 1<<20)
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		n, readErr := in.Read(buffer)
		if _, err := out.Write(buffer[:n]); err != nil {
			return err
		}
		size += int64(n)
		*done += int64(n)
		progress(*done)
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if size != info.Size() {
		return io.ErrUnexpectedEOF
	}
	if err := out.Sync(); err != nil {
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	// A disc the kit has unpacked already is known by its files' times.
	return os.Chtimes(target, info.ModTime(), info.ModTime())
}

// gameSource is the folder to read game from and the row to read it with:
// its copy on the card when it has a current one, else its games folder.
func (s *Service) gameSource(game catalog.Game) (catalog.Root, catalog.Game, bool) {
	root, ok := s.libraryRoot(game.LibraryID)
	c := s.favoriteCopies
	if !ok || c == nil || !c.onShare(root.Path) {
		return root, game, ok
	}
	c.mu.Lock()
	ready, copied := c.ready[game.ID]
	c.mu.Unlock()
	if !copied || ready != copySourceOf(game) {
		return root, game, true
	}
	own := game.RelativePath
	if game.System == protocol.Model3Platform {
		own, _, _ = strings.Cut(own, "#")
	}
	info, err := os.Lstat(filepath.Join(c.gameDir(game.ID), filepath.FromSlash(own)))
	if err != nil || !info.Mode().IsRegular() || info.Size() != game.Fingerprint.SourceSize {
		return root, game, true
	}
	// The card may keep times less exactly than the share.
	root.Path, game.Fingerprint.ModifiedNS = c.gameDir(game.ID), info.ModTime().UnixNano()
	return root, game, true
}

// FavoriteCopies reports the favourites kept on the card.
func (s *Service) FavoriteCopies(ctx context.Context) (FavoriteCopies, error) {
	c := s.favoriteCopies
	if c == nil || s.networkShares != nil && !s.networkShares.Supported() {
		return FavoriteCopies{}, ErrNetworkSharesUnavailable
	}
	copies, err := c.catalog.LocalCopies(ctx)
	if err != nil {
		return FavoriteCopies{}, canonicalError(protocol.CodeInternal, safeContextError(err))
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	out := FavoriteCopies{Enabled: !c.off, Games: len(copies), Copying: c.copying, Problems: append([]FavoriteCopyProblem{}, c.problems...)}
	for _, copy := range copies {
		out.Bytes += copy.Bytes
	}
	return out, nil
}

// SetFavoriteCopies turns copying on or off. Off keeps the copies there are:
// each goes when its game stops being a favourite.
func (s *Service) SetFavoriteCopies(ctx context.Context, enabled bool) (FavoriteCopies, error) {
	c := s.favoriteCopies
	if c == nil {
		return FavoriteCopies{}, ErrNetworkSharesUnavailable
	}
	data, err := json.Marshal(map[string]bool{"off": !enabled})
	if err == nil {
		if err = os.MkdirAll(c.dir, 0o755); err == nil {
			err = replaceFile(filepath.Join(c.dir, favoriteCopiesSettings), data)
		}
	}
	if err != nil {
		return FavoriteCopies{}, canonicalError(protocol.CodeInternal, nil)
	}
	c.mu.Lock()
	c.off = !enabled
	if !enabled {
		c.problems = nil
		if c.cancel != nil {
			c.cancel()
		}
	}
	c.mu.Unlock()
	c.look()
	return s.FavoriteCopies(ctx)
}

func replaceFile(name string, data []byte) error {
	temp, err := os.CreateTemp(filepath.Dir(name), ".new-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	_, err = temp.Write(data)
	if err = errors.Join(err, temp.Sync(), temp.Close()); err != nil {
		return err
	}
	return os.Rename(temp.Name(), name)
}

// FavoriteCopy tells how it stands with one favourite's copy.
func (s *Service) FavoriteCopy(ctx context.Context, gameID string) FavoriteCopy {
	c := s.favoriteCopies
	if c == nil {
		return FavoriteCopy{}
	}
	c.mu.Lock()
	off, copying := c.off, c.copying
	_, ready := c.ready[gameID]
	problem := slices.IndexFunc(c.problems, func(p FavoriteCopyProblem) bool { return p.GameID == gameID })
	reason := ""
	if problem >= 0 {
		reason = c.problems[problem].Reason
	}
	c.mu.Unlock()
	switch {
	case copying != nil && copying.GameID == gameID:
		percent := 0
		if copying.TotalBytes > 0 {
			percent = int(copying.DoneBytes * 100 / copying.TotalBytes)
		}
		return FavoriteCopy{State: FavoriteCopyCopying, Percent: percent}
	case ready:
		return FavoriteCopy{State: FavoriteCopyReady}
	case off:
		return FavoriteCopy{}
	case reason != "":
		return FavoriteCopy{State: reason}
	}
	game, err := s.catalog.Game(ctx, gameID)
	if err != nil {
		return FavoriteCopy{}
	}
	if root, ok := s.libraryRoot(game.LibraryID); !ok || !c.onShare(root.Path) {
		return FavoriteCopy{}
	}
	return FavoriteCopy{State: FavoriteCopyWaiting}
}
