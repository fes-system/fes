// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"container/list"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	stdimg "image"
	_ "image/jpeg"
	"image/png"
	"io"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/packagestore"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/ui/rooms"
	"github.com/fes-system/fes/sources/software/ui/theme"
)

const (
	// Shared SD paths synced with Linux (kitsoftware.PersistentStateDir & FESDATA3).
	LinuxTenfootRoomsDir      = "fogcast/state/FogCast/rooms"
	FESData3RoomsDir          = "fesdata3/rooms"
	LinuxTenfootThemesDir     = "fogcast/state/FogCast/themes"
	FESData3ThemesDir         = "fesdata3/themes"
	LinuxTenfootThumbCacheDir = "fogcast/state/FogCast/catalog-cache/thumbnails"
	FESData3ThumbCacheDir     = "fesdata3/catalog-cache/thumbnails"
	FESData3ArtworkDir        = "fesdata3/artwork"

	maxStartupRoomPacks         = 32
	maxStartupRoomFiles         = 256
	maxStartupRoomFileBytes     = 2 << 20
	maxStartupRoomTotalBytes    = 8 << 20
	maxStartupThemeFiles        = 32
	maxStartupThemeBytes        = 64 << 10
	maxStartupArtworkBytes      = 512 << 10
	maxStartupArtworkTotalBytes = 8 << 20
	maxStartupThumbFiles        = 64
	maxStartupThumbFileBytes    = 512 << 10
	maxStartupThumbDecodedBytes = 8 << 20
	maxProgramThumbCacheBytes   = 16 << 20
	maxProgramThumbEdge         = 4096
)

var (
	validThumbHandleRE     = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	validArtworkHandleRE   = regexp.MustCompile(`^[0-9a-f]{64}$`)
	validRoomRevisionHexRE = regexp.MustCompile(`^[0-9a-f]{64}$`)
)

// ProgramArtworkAsset holds raw validated JPEG/PNG bytes read at startup for a
// single content-addressed handle.
type ProgramArtworkAsset struct {
	MIME string
	Data []byte
}

func checkStoreLeaseErr(store *packagestore.Store, err error) error {
	if _, activeErr := store.ActiveReceipt(); activeErr != nil {
		return errors.Join(err, activeErr)
	}
	return nil
}

func listStoreDir(ctx context.Context, store *packagestore.Store, dir string) ([]fs.DirEntry, error) {
	entries, err := store.ReadDataDir(ctx, dir)
	if err != nil {
		if leaseErr := checkStoreLeaseErr(store, err); leaseErr != nil {
			return nil, leaseErr
		}
		return nil, nil
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	return entries, nil
}

type startupMemFS map[string][]byte

type startupMemFileInfo struct {
	name string
	size int64
	dir  bool
}

func (i startupMemFileInfo) Name() string { return i.name }
func (i startupMemFileInfo) Size() int64  { return i.size }
func (i startupMemFileInfo) Mode() fs.FileMode {
	if i.dir {
		return fs.ModeDir | 0o755
	}
	return 0o644
}
func (i startupMemFileInfo) ModTime() time.Time { return time.Time{} }
func (i startupMemFileInfo) IsDir() bool        { return i.dir }
func (i startupMemFileInfo) Sys() any           { return nil }

type startupMemFile struct {
	info startupMemFileInfo
	r    *bytes.Reader
}

func (f *startupMemFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *startupMemFile) Read(b []byte) (int, error) { return f.r.Read(b) }
func (f *startupMemFile) Close() error               { return nil }

type startupMemDir struct {
	info    startupMemFileInfo
	entries []fs.DirEntry
	offset  int
}

func (d *startupMemDir) Stat() (fs.FileInfo, error) { return d.info, nil }
func (d *startupMemDir) Read([]byte) (int, error)   { return 0, fs.ErrInvalid }
func (d *startupMemDir) Close() error               { return nil }
func (d *startupMemDir) ReadDir(n int) ([]fs.DirEntry, error) {
	if d.offset >= len(d.entries) {
		if n <= 0 {
			return nil, nil
		}
		return nil, io.EOF
	}
	if n <= 0 || d.offset+n > len(d.entries) {
		out := d.entries[d.offset:]
		d.offset = len(d.entries)
		return out, nil
	}
	out := d.entries[d.offset : d.offset+n]
	d.offset += n
	return out, nil
}

func (m startupMemFS) dirEntries(dir string) ([]fs.DirEntry, bool) {
	prefix := ""
	if dir != "." {
		prefix = dir + "/"
	}
	seen := map[string]startupMemFileInfo{}
	hasAny := dir == "."
	for k, data := range m {
		if prefix != "" {
			if !strings.HasPrefix(k, prefix) {
				continue
			}
			hasAny = true
		}
		rest := strings.TrimPrefix(k, prefix)
		if rest == "" {
			continue
		}
		if slash := strings.IndexByte(rest, '/'); slash >= 0 {
			sub := rest[:slash]
			if _, ok := seen[sub]; !ok {
				seen[sub] = startupMemFileInfo{name: sub, dir: true}
			}
		} else {
			seen[rest] = startupMemFileInfo{name: rest, size: int64(len(data))}
		}
	}
	if !hasAny {
		return nil, false
	}
	names := make([]string, 0, len(seen))
	for name := range seen {
		names = append(names, name)
	}
	sort.Strings(names)
	out := make([]fs.DirEntry, 0, len(names))
	for _, name := range names {
		out = append(out, fs.FileInfoToDirEntry(seen[name]))
	}
	return out, true
}

func (m startupMemFS) Stat(name string) (fs.FileInfo, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrInvalid}
	}
	if data, ok := m[name]; ok {
		return startupMemFileInfo{name: path.Base(name), size: int64(len(data))}, nil
	}
	if _, ok := m.dirEntries(name); ok {
		base := "."
		if name != "." {
			base = path.Base(name)
		}
		return startupMemFileInfo{name: base, dir: true}, nil
	}
	return nil, &fs.PathError{Op: "stat", Path: name, Err: fs.ErrNotExist}
}

func (m startupMemFS) Open(name string) (fs.File, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrInvalid}
	}
	if data, ok := m[name]; ok {
		return &startupMemFile{
			info: startupMemFileInfo{name: path.Base(name), size: int64(len(data))},
			r:    bytes.NewReader(data),
		}, nil
	}
	if entries, ok := m.dirEntries(name); ok {
		base := "."
		if name != "." {
			base = path.Base(name)
		}
		return &startupMemDir{info: startupMemFileInfo{name: base, dir: true}, entries: entries}, nil
	}
	return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
}

func (m startupMemFS) ReadDir(name string) ([]fs.DirEntry, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	if _, ok := m[name]; ok {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrInvalid}
	}
	entries, ok := m.dirEntries(name)
	if !ok {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	return entries, nil
}

func (m startupMemFS) ReadFile(name string) ([]byte, error) {
	if !fs.ValidPath(name) {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrInvalid}
	}
	data, ok := m[name]
	if !ok {
		return nil, &fs.PathError{Op: "readfile", Path: name, Err: fs.ErrNotExist}
	}
	return bytes.Clone(data), nil
}

func readStoreTreeToMapFS(
	ctx context.Context,
	store *packagestore.Store,
	storeDir string,
	mapPrefix string,
	dst startupMemFS,
	filesUsed *int,
	bytesUsed *int64,
	maxFiles int,
	maxFileBytes int64,
	maxTotalBytes int64,
) error {
	entries, err := listStoreDir(ctx, store, storeDir)
	if err != nil || len(entries) == 0 {
		return err
	}
	for _, entry := range entries {
		name := entry.Name()
		if name == "." || name == ".." {
			continue
		}
		storePath := storeDir + "/" + name
		mapPath := name
		if mapPrefix != "" {
			mapPath = mapPrefix + "/" + name
		}
		if entry.IsDir() {
			if strings.HasPrefix(name, ".") {
				continue
			}
			if err := readStoreTreeToMapFS(ctx, store, storePath, mapPath, dst, filesUsed, bytesUsed, maxFiles, maxFileBytes, maxTotalBytes); err != nil {
				return err
			}
			continue
		}
		if *filesUsed >= maxFiles || strings.HasPrefix(name, ".") {
			continue
		}
		info, err := store.StatDataFile(ctx, storePath)
		if err != nil {
			if leaseErr := checkStoreLeaseErr(store, err); leaseErr != nil {
				return leaseErr
			}
			continue
		}
		sz := info.Size()
		if !info.Mode().IsRegular() || sz < 0 || sz > maxFileBytes || *bytesUsed+sz > maxTotalBytes {
			continue
		}
		data, err := store.ReadDataFile(ctx, storePath, maxFileBytes)
		if err != nil {
			if leaseErr := checkStoreLeaseErr(store, err); leaseErr != nil {
				return leaseErr
			}
			continue
		}
		dst[mapPath] = data
		*filesUsed++
		*bytesUsed += int64(len(data))
	}
	return nil
}

// ReadStartupRooms loads bounded custom/installed room packs from FESDATA3
// (fesdata3/rooms) and Linux's persistent Tenfoot directory
// (fogcast/state/FogCast/rooms), merging user packs over shared FESDATA3 packs.
func ReadStartupRooms(ctx context.Context, store *packagestore.Store) ([]rooms.Pack, string, error) {
	if ctx == nil || store == nil {
		return nil, "", nil
	}
	var groups [][]rooms.Pack
	label := ""
	filesUsed := 0
	var bytesUsed int64

	for _, root := range []string{FESData3RoomsDir, LinuxTenfootRoomsDir} {
		rootEntries, err := listStoreDir(ctx, store, root)
		if err != nil {
			return nil, "", err
		}
		if len(rootEntries) == 0 {
			continue
		}
		if label == "" || root == LinuxTenfootRoomsDir {
			label = root
		}
		fsys := startupMemFS{}
		packCount := 0
		for _, de := range rootEntries {
			name := de.Name()
			if !de.IsDir() || strings.HasPrefix(name, ".") || packCount >= maxStartupRoomPacks {
				continue
			}
			packDir := root + "/" + name
			if _, statErr := store.StatDataFile(ctx, packDir+"/"+rooms.ManifestName); statErr != nil {
				if leaseErr := checkStoreLeaseErr(store, statErr); leaseErr != nil {
					return nil, "", leaseErr
				}
				continue
			}
			if err := readStoreTreeToMapFS(ctx, store, packDir, name, fsys, &filesUsed, &bytesUsed, maxStartupRoomFiles, maxStartupRoomFileBytes, maxStartupRoomTotalBytes); err != nil {
				return nil, "", err
			}
			packCount++
		}
		if selData, selErr := store.ReadDataFile(ctx, root+"/.installed/selected.json", 64<<10); selErr == nil {
			var selected map[string]struct {
				Current string `json:"current"`
			}
			if json.Unmarshal(selData, &selected) == nil && len(selected) > 0 {
				fsys[".installed/selected.json"] = selData
				seenRev := map[string]bool{}
				for _, s := range selected {
					rev := strings.TrimSpace(s.Current)
					if !validRoomRevisionHexRE.MatchString(rev) || seenRev[rev] || packCount >= maxStartupRoomPacks {
						continue
					}
					seenRev[rev] = true
					revDir := root + "/.installed/" + rev
					if err := readStoreTreeToMapFS(ctx, store, revDir, ".installed/"+rev, fsys, &filesUsed, &bytesUsed, maxStartupRoomFiles, maxStartupRoomFileBytes, maxStartupRoomTotalBytes); err != nil {
						return nil, "", err
					}
					packCount++
				}
			}
		} else if leaseErr := checkStoreLeaseErr(store, selErr); leaseErr != nil {
			return nil, "", leaseErr
		}
		if len(fsys) == 0 {
			continue
		}
		packs, loadErr := rooms.LoadFS(fsys, root)
		if loadErr == nil && len(packs) > 0 {
			groups = append(groups, packs)
		}
	}
	if len(groups) == 0 {
		return nil, label, nil
	}
	return rooms.NewIndex(groups...).Packs, label, nil
}

// ReadStartupThemes loads bounded custom themes from FESDATA3 (fesdata3/themes)
// and Linux's persistent Tenfoot directory (fogcast/state/FogCast/themes).
func ReadStartupThemes(ctx context.Context, store *packagestore.Store) ([]theme.InstalledTheme, error) {
	if ctx == nil || store == nil {
		return nil, nil
	}
	byID := map[string]theme.InstalledTheme{}
	for _, root := range []string{FESData3ThemesDir, LinuxTenfootThemesDir} {
		entries, err := listStoreDir(ctx, store, root)
		if err != nil {
			return nil, err
		}
		if len(entries) == 0 {
			continue
		}
		fsys := startupMemFS{}
		count := 0
		for _, de := range entries {
			name := de.Name()
			if de.IsDir() || strings.HasPrefix(name, ".") || strings.HasSuffix(name, ".tmp") || count >= maxStartupThemeFiles {
				continue
			}
			ext := strings.ToLower(path.Ext(name))
			if ext != ".toml" && ext != ".json" {
				continue
			}
			data, readErr := store.ReadDataFile(ctx, root+"/"+name, maxStartupThemeBytes)
			if readErr != nil {
				if leaseErr := checkStoreLeaseErr(store, readErr); leaseErr != nil {
					return nil, leaseErr
				}
				continue
			}
			fsys[name] = data
			count++
		}
		if len(fsys) == 0 {
			continue
		}
		items, err := theme.ListInstalledFS(fsys)
		if err != nil {
			continue
		}
		for _, it := range items {
			it.Path = root + "/" + it.Path
			byID[strings.ToLower(it.ID)] = it
		}
	}
	if len(byID) == 0 {
		return nil, nil
	}
	out := make([]theme.InstalledTheme, 0, len(byID))
	for _, it := range byID {
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out, nil
}

func sniffArtworkMIME(data []byte) string {
	if len(data) >= 8 && string(data[:8]) == "\x89PNG\r\n\x1a\n" {
		return "image/png"
	}
	if len(data) >= 3 && data[0] == 0xff && data[1] == 0xd8 && data[2] == 0xff {
		return "image/jpeg"
	}
	return ""
}

func candidateArtworkPathsForEntry(e ProgramEntry) []string {
	var paths []string
	seen := map[string]bool{}
	add := func(p string) {
		if p != "" && !seen[p] {
			seen[p] = true
			paths = append(paths, p)
		}
	}
	exts := []string{".png", ".jpg", ".jpeg"}
	addMediaSidecars := func(mediaPath string) {
		if !strings.HasPrefix(mediaPath, FESData3GamesRoot+"/") && !strings.HasPrefix(mediaPath, FESData3DiskImagesRoot+"/") {
			return
		}
		dir := path.Dir(mediaPath)
		stem := strings.TrimSuffix(path.Base(mediaPath), path.Ext(mediaPath))
		if stem == "" {
			return
		}
		for _, ext := range exts {
			add(dir + "/" + stem + ext)
		}
		for _, ext := range exts {
			add(dir + "/covers/" + stem + ext)
		}
	}
	addMediaSidecars(e.Request.Tape.Path)
	addMediaSidecars(e.Request.Disk.Path)
	for _, p := range e.Request.Parts {
		addMediaSidecars(p.Path)
	}
	for _, ext := range exts {
		add(FESData3ArtworkDir + "/" + e.ID + ext)
	}
	return paths
}

// ReadStartupArtwork discovers sidecar cover images under fesdata3/games and
// fesdata3/artwork for Startup ProgramEntries, indexed by content SHA-256 handle.
func ReadStartupArtwork(ctx context.Context, store *packagestore.Store, entries []ProgramEntry) (map[string]string, map[string]ProgramArtworkAsset, error) {
	if ctx == nil || store == nil || len(entries) == 0 {
		return nil, nil, nil
	}
	gameCovers := map[string]string{}
	assets := map[string]ProgramArtworkAsset{}
	var totalBytes int64
	for _, e := range entries {
		if totalBytes >= maxStartupArtworkTotalBytes {
			break
		}
		for _, candidate := range candidateArtworkPathsForEntry(e) {
			info, statErr := store.StatDataFile(ctx, candidate)
			if statErr != nil {
				if leaseErr := checkStoreLeaseErr(store, statErr); leaseErr != nil {
					return nil, nil, leaseErr
				}
				continue
			}
			sz := info.Size()
			if !info.Mode().IsRegular() || sz < 16 || sz > maxStartupArtworkBytes || totalBytes+sz > maxStartupArtworkTotalBytes {
				continue
			}
			data, readErr := store.ReadDataFile(ctx, candidate, maxStartupArtworkBytes)
			if readErr != nil {
				if leaseErr := checkStoreLeaseErr(store, readErr); leaseErr != nil {
					return nil, nil, leaseErr
				}
				continue
			}
			mime := sniffArtworkMIME(data)
			if mime == "" {
				continue
			}
			sum := sha256.Sum256(data)
			handle := hex.EncodeToString(sum[:])
			gameCovers[e.ID] = handle
			if _, exists := assets[handle]; !exists {
				assets[handle] = ProgramArtworkAsset{MIME: mime, Data: data}
				totalBytes += int64(len(data))
			}
			break
		}
	}
	if len(gameCovers) == 0 {
		return nil, nil, nil
	}
	return gameCovers, assets, nil
}

type programThumbKey struct {
	handle string
	maxW   int
	maxH   int
}

type programThumbEntry struct {
	key   programThumbKey
	img   *stdimg.RGBA
	bytes int64
}

// ProgramThumbCache is a bounded in-memory LRU cache implementing
// tenfoot.ArtworkThumbCache for TamaGo bare-metal artwork rendering.
type ProgramThumbCache struct {
	mu       sync.Mutex
	maxBytes int64
	curBytes int64
	lru      *list.List
	items    map[programThumbKey]*list.Element
}

// NewProgramThumbCache constructs a bounded RAM thumbnail cache.
func NewProgramThumbCache(maxBytes int64) *ProgramThumbCache {
	if maxBytes <= 0 {
		maxBytes = maxProgramThumbCacheBytes
	}
	return &ProgramThumbCache{
		maxBytes: maxBytes,
		lru:      list.New(),
		items:    map[programThumbKey]*list.Element{},
	}
}

func thumbKeyValid(handle string, maxW, maxH int) bool {
	return validThumbHandleRE.MatchString(handle) &&
		maxW > 0 && maxH > 0 &&
		maxW <= maxProgramThumbEdge && maxH <= maxProgramThumbEdge
}

func (c *ProgramThumbCache) Get(handle string, maxW, maxH int) (*stdimg.RGBA, bool) {
	if c == nil || !thumbKeyValid(handle, maxW, maxH) {
		return nil, false
	}
	key := programThumbKey{handle: handle, maxW: maxW, maxH: maxH}
	c.mu.Lock()
	defer c.mu.Unlock()
	elem, ok := c.items[key]
	if !ok {
		return nil, false
	}
	c.lru.MoveToFront(elem)
	return elem.Value.(*programThumbEntry).img, true
}

func (c *ProgramThumbCache) Put(handle string, maxW, maxH int, src stdimg.Image) (*stdimg.RGBA, error) {
	if c == nil {
		return nil, fmt.Errorf("thumbnail cache is nil")
	}
	if !thumbKeyValid(handle, maxW, maxH) {
		return nil, fmt.Errorf("invalid thumbnail key %q (%dx%d)", handle, maxW, maxH)
	}
	if src == nil {
		return nil, fmt.Errorf("thumbnail source image is nil")
	}
	scaled := corecatalog.DownscaleThumbnail(src, maxW, maxH)
	entryBytes := int64(len(scaled.Pix))
	if entryBytes <= 0 {
		return scaled, nil
	}
	c.storeRGBA(handle, maxW, maxH, scaled, entryBytes)
	return scaled, nil
}

func (c *ProgramThumbCache) storeRGBA(handle string, maxW, maxH int, img *stdimg.RGBA, entryBytes int64) {
	if entryBytes > c.maxBytes {
		return
	}
	key := programThumbKey{handle: handle, maxW: maxW, maxH: maxH}
	c.mu.Lock()
	defer c.mu.Unlock()
	if elem, exists := c.items[key]; exists {
		old := elem.Value.(*programThumbEntry)
		c.curBytes -= old.bytes
		old.img = img
		old.bytes = entryBytes
		c.curBytes += entryBytes
		c.lru.MoveToFront(elem)
	} else {
		elem := c.lru.PushFront(&programThumbEntry{key: key, img: img, bytes: entryBytes})
		c.items[key] = elem
		c.curBytes += entryBytes
	}
	for c.curBytes > c.maxBytes && c.lru.Len() > 0 {
		back := c.lru.Back()
		if back == nil {
			break
		}
		ev := c.lru.Remove(back).(*programThumbEntry)
		delete(c.items, ev.key)
		c.curBytes -= ev.bytes
	}
}

// Len returns the number of cached thumbnail entries.
func (c *ProgramThumbCache) Len() int {
	if c == nil {
		return 0
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.items)
}

func parseThumbFileName(name string) (handle string, maxW, maxH int, ok bool) {
	if !strings.HasSuffix(name, ".png") {
		return "", 0, 0, false
	}
	stem := strings.TrimSuffix(name, ".png")
	idx := strings.LastIndexByte(stem, '_')
	if idx <= 0 || idx+1 >= len(stem) {
		return "", 0, 0, false
	}
	handle = stem[:idx]
	if !validThumbHandleRE.MatchString(handle) {
		return "", 0, 0, false
	}
	dims := stem[idx+1:]
	wStr, hStr, hasX := strings.Cut(dims, "x")
	if !hasX {
		return "", 0, 0, false
	}
	w, errW := strconv.Atoi(wStr)
	h, errH := strconv.Atoi(hStr)
	if errW != nil || errH != nil || !thumbKeyValid(handle, w, h) {
		return "", 0, 0, false
	}
	return handle, w, h, true
}

// LoadStartupThumbCache preloads pre-scaled cover thumbnail PNGs written by
// Linux's ThumbnailCache (fesdata3/catalog-cache/thumbnails and
// fogcast/state/FogCast/catalog-cache/thumbnails) into a bounded RAM cache.
func LoadStartupThumbCache(ctx context.Context, store *packagestore.Store) (*ProgramThumbCache, error) {
	cache := NewProgramThumbCache(maxProgramThumbCacheBytes)
	if ctx == nil || store == nil {
		return cache, nil
	}
	filesLoaded := 0
	var decodedBytes int64
	for _, dir := range []string{FESData3ThumbCacheDir, LinuxTenfootThumbCacheDir} {
		if filesLoaded >= maxStartupThumbFiles || decodedBytes >= maxStartupThumbDecodedBytes {
			break
		}
		entries, err := listStoreDir(ctx, store, dir)
		if err != nil {
			return nil, err
		}
		for _, de := range entries {
			if filesLoaded >= maxStartupThumbFiles || decodedBytes >= maxStartupThumbDecodedBytes {
				break
			}
			if de.IsDir() {
				continue
			}
			handle, maxW, maxH, ok := parseThumbFileName(de.Name())
			if !ok {
				continue
			}
			data, readErr := store.ReadDataFile(ctx, dir+"/"+de.Name(), maxStartupThumbFileBytes)
			if readErr != nil {
				if leaseErr := checkStoreLeaseErr(store, readErr); leaseErr != nil {
					return nil, leaseErr
				}
				continue
			}
			cfg, err := png.DecodeConfig(bytes.NewReader(data))
			if err != nil || cfg.Width < 1 || cfg.Height < 1 || cfg.Width > maxProgramThumbEdge || cfg.Height > maxProgramThumbEdge {
				continue
			}
			rgbaBytes := int64(cfg.Width) * int64(cfg.Height) * 4
			if decodedBytes+rgbaBytes > maxStartupThumbDecodedBytes {
				continue
			}
			img, err := png.Decode(bytes.NewReader(data))
			if err != nil {
				continue
			}
			if _, err := cache.Put(handle, maxW, maxH, img); err != nil {
				continue
			}
			filesLoaded++
			decodedBytes += rgbaBytes
		}
	}
	return cache, nil
}
