// SPDX-License-Identifier: GPL-3.0-or-later

package agentapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"path"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// DefaultContentCacheRoot is the shared FESDATA3 directory used by both Linux
	// (/media/fat/fogcast/cache) and bare-metal TamaGo.
	DefaultContentCacheRoot = "fogcast/cache"
	// DefaultContentCacheMaxBytes bounds the total cached ROM size.
	DefaultContentCacheMaxBytes int64 = 2 << 30
	// DefaultContentCacheReserveBytes keeps free headroom on FESDATA3.
	DefaultContentCacheReserveBytes int64 = 32 << 20

	contentCacheLaunchMapFile   = "launch-map.json"
	contentCacheLaunchMapFormat = 1
	maxContentLaunchMapBytes    = 4 << 20
	contentCacheChunkBytes      = 32 << 10
)

// ContentFS abstracts pure-Go filesystem access over FESDATA3 ext4 (or an
// in-memory filesystem in tests) for V2 content cache and mesh content stores.
type ContentFS interface {
	ReadDir(ctx context.Context, relDir string) ([]fs.DirEntry, error)
	Stat(ctx context.Context, relPath string) (fs.FileInfo, error)
	ReadFile(ctx context.Context, relPath string) ([]byte, error)
	WriteAtomic(ctx context.Context, relPath string, data []byte) error
	Remove(ctx context.Context, relPath string) error
	StatFS(ctx context.Context) (totalBytes, freeBytes uint64, err error)
}

var contentCacheExtensions = map[protocol.System]map[string]struct{}{
	protocol.SystemMegaDrive:       {"md": {}, "gen": {}, "bin": {}},
	protocol.SystemSNES:            {"sfc": {}, "smc": {}, "bin": {}},
	protocol.SystemNES:             {"nes": {}},
	protocol.SystemGameBoy:         {"gb": {}},
	protocol.SystemGameBoyColor:    {"gbc": {}},
	protocol.SystemGBA:             {"gba": {}},
	protocol.SystemSMS:             {"sms": {}},
	protocol.SystemGameGear:        {"gg": {}},
	protocol.SystemPCE:             {"pce": {}},
	protocol.SystemAtari2600:       {"a26": {}, "bin": {}},
	protocol.SystemAtari7800:       {"a78": {}, "bin": {}},
	protocol.SystemColecoVision:    {"col": {}, "bin": {}, "rom": {}},
	protocol.SystemAtariLynx:       {"lnx": {}, "lyx": {}},
	protocol.SystemWonderSwan:      {"ws": {}},
	protocol.SystemWonderSwanColor: {"wsc": {}},
	protocol.SystemIntellivision:   {"rom": {}, "int": {}, "bin": {}},
}

// ContentCacheConfig configures a pure-Go ContentCache.
type ContentCacheConfig struct {
	FS           ContentFS
	Root         string
	MaxBytes     int64
	ReserveBytes int64
}

type contentCacheKey struct {
	system    protocol.System
	sha256    string
	extension string
}

type contentVerifyMemo struct {
	size        int64
	modTimeNano int64
	verified    bool
}

type contentLaunchMapFile struct {
	Format  int                             `json:"format"`
	Entries map[string]contentLaunchMapItem `json:"entries"`
}

type contentLaunchMapItem struct {
	GameID  string                   `json:"game_id"`
	System  protocol.System          `json:"system"`
	Content protocol.ContentIdentity `json:"content"`
}

// ContentCache serves the FogCast V2 ROM cache API (/v2/cache and
// /v2/hostless/identity/{game_id}) on top of a ContentFS.
type ContentCache struct {
	fs           ContentFS
	root         string
	maxBytes     int64
	reserveBytes int64
	uploadGate   chan struct{}

	mu    sync.Mutex
	memos map[contentCacheKey]contentVerifyMemo
}

// NewContentCache constructs a ContentCache backed by cfg.FS.
func NewContentCache(cfg ContentCacheConfig) *ContentCache {
	root := strings.Trim(path.Clean(strings.TrimSpace(cfg.Root)), "/")
	if root == "" || root == "." {
		root = DefaultContentCacheRoot
	}
	maxBytes := cfg.MaxBytes
	if maxBytes <= 0 {
		maxBytes = DefaultContentCacheMaxBytes
	}
	reserveBytes := cfg.ReserveBytes
	if reserveBytes < 0 {
		reserveBytes = DefaultContentCacheReserveBytes
	}
	return &ContentCache{
		fs:           cfg.FS,
		root:         root,
		maxBytes:     maxBytes,
		reserveBytes: reserveBytes,
		uploadGate:   make(chan struct{}, 1),
		memos:        make(map[contentCacheKey]contentVerifyMemo),
	}
}

func (c *ContentCache) relPath(system protocol.System, key protocol.ContentKey) (string, *protocol.APIError) {
	if err := protocol.ValidateSystem(system); err != nil {
		return "", &protocol.APIError{Code: protocol.CodeUnsupportedSystem, Message: "system is not registered for the target cache"}
	}
	if err := protocol.ValidateContentKey(key); err != nil {
		return "", &protocol.APIError{Code: protocol.CodeBadRequest, Message: "content key is invalid"}
	}
	allowed, ok := contentCacheExtensions[system]
	if !ok {
		return "", &protocol.APIError{Code: protocol.CodeUnsupportedSystem, Message: "system is not registered for the target cache"}
	}
	if _, ok := allowed[key.Extension]; !ok {
		return "", &protocol.APIError{Code: protocol.CodeUnsupportedSystem, Message: "content extension is not supported for the selected system"}
	}
	return path.Join(c.root, string(system), key.SHA256+"."+key.Extension), nil
}

func parseContentCacheFilename(name string, allowed map[string]struct{}) (protocol.ContentKey, bool) {
	dot := strings.LastIndexByte(name, '.')
	if dot <= 0 || dot == len(name)-1 {
		return protocol.ContentKey{}, false
	}
	ext := name[dot+1:]
	if _, ok := allowed[ext]; !ok {
		return protocol.ContentKey{}, false
	}
	key := protocol.ContentKey{
		SHA256:    name[:dot],
		Extension: ext,
	}
	if protocol.ValidateContentKey(key) != nil || name != key.SHA256+"."+key.Extension {
		return protocol.ContentKey{}, false
	}
	return key, true
}

type cacheDiskItem struct {
	key     contentCacheKey
	relPath string
	size    int64
	modTime time.Time
}

func (c *ContentCache) scanLocked(ctx context.Context) ([]cacheDiskItem, int64, *protocol.APIError) {
	var items []cacheDiskItem
	var used int64
	for sys, allowed := range contentCacheExtensions {
		if err := ctx.Err(); err != nil {
			return nil, 0, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "cache scan canceled"}
		}
		dir := path.Join(c.root, string(sys))
		entries, err := c.fs.ReadDir(ctx, dir)
		if err != nil {
			if errors.Is(err, fs.ErrNotExist) {
				continue
			}
			return nil, 0, &protocol.APIError{Code: protocol.CodeInternal, Message: "cache directory cannot be read"}
		}
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			key, ok := parseContentCacheFilename(entry.Name(), allowed)
			if !ok {
				continue
			}
			info, err := entry.Info()
			if err != nil || !info.Mode().IsRegular() || info.Size() < 0 {
				continue
			}
			used += info.Size()
			items = append(items, cacheDiskItem{
				key:     contentCacheKey{system: sys, sha256: key.SHA256, extension: key.Extension},
				relPath: path.Join(dir, entry.Name()),
				size:    info.Size(),
				modTime: info.ModTime(),
			})
		}
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].key.system != items[j].key.system {
			return items[i].key.system < items[j].key.system
		}
		if items[i].key.sha256 != items[j].key.sha256 {
			return items[i].key.sha256 < items[j].key.sha256
		}
		return items[i].key.extension < items[j].key.extension
	})
	return items, used, nil
}

// CacheIndex returns the lease-free ROM cache inventory and free-space budget.
func (c *ContentCache) CacheIndex(ctx context.Context) (protocol.CacheIndex, *protocol.APIError) {
	if c == nil || c.fs == nil {
		return protocol.CacheIndex{Entries: []protocol.CacheIndexEntry{}}, &protocol.APIError{Code: protocol.CodeInternal, Message: "content cache unavailable"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	c.mu.Lock()
	items, used, apiErr := c.scanLocked(ctx)
	c.mu.Unlock()
	if apiErr != nil {
		return protocol.CacheIndex{}, apiErr
	}
	entries := make([]protocol.CacheIndexEntry, 0, len(items))
	for _, it := range items {
		entries = append(entries, protocol.CacheIndexEntry{
			System:    it.key.system,
			SHA256:    it.key.sha256,
			Size:      it.size,
			Extension: it.key.extension,
		})
	}
	free := c.maxBytes - used
	if free < 0 {
		free = 0
	}
	if _, fsFree, err := c.fs.StatFS(ctx); err == nil {
		avail := int64(fsFree) - c.reserveBytes
		if fsFree < uint64(c.reserveBytes) {
			avail = 0
		}
		if avail < free {
			free = avail
		}
	}
	return protocol.CacheIndex{
		UsedBytes: used,
		MaxBytes:  c.maxBytes,
		FreeBytes: free,
		Entries:   entries,
	}, nil
}

// Probe verifies whether the requested content object exists and matches its SHA-256.
func (c *ContentCache) Probe(ctx context.Context, system protocol.System, key protocol.ContentKey) (protocol.CacheProbeResponse, *protocol.APIError) {
	if c == nil || c.fs == nil {
		return protocol.CacheProbeResponse{Present: false}, &protocol.APIError{Code: protocol.CodeInternal, Message: "content cache unavailable"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	rel, apiErr := c.relPath(system, key)
	if apiErr != nil {
		return protocol.CacheProbeResponse{Present: false}, apiErr
	}
	if err := ctx.Err(); err != nil {
		return protocol.CacheProbeResponse{Present: false}, &protocol.APIError{Code: protocol.CodeInternal, Message: "cache verification was canceled"}
	}

	ck := contentCacheKey{system: system, sha256: key.SHA256, extension: key.Extension}
	info, err := c.fs.Stat(ctx, rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			c.mu.Lock()
			delete(c.memos, ck)
			c.mu.Unlock()
			return protocol.CacheProbeResponse{Present: false}, nil
		}
		return protocol.CacheProbeResponse{Present: false}, &protocol.APIError{Code: protocol.CodeInternal, Message: "cache entry cannot be inspected"}
	}
	if !info.Mode().IsRegular() || info.Size() < 1 || info.Size() > protocol.MaxContentBytes {
		return protocol.CacheProbeResponse{Present: false}, nil
	}

	modNano := info.ModTime().UnixNano()
	c.mu.Lock()
	memo, ok := c.memos[ck]
	c.mu.Unlock()
	if ok && memo.size == info.Size() && memo.modTimeNano == modNano {
		if !memo.verified {
			return protocol.CacheProbeResponse{Present: false}, nil
		}
		sysCopy := system
		return protocol.CacheProbeResponse{
			Present: true,
			System:  &sysCopy,
			Content: &protocol.ContentIdentity{SHA256: key.SHA256, Size: memo.size, Extension: key.Extension},
		}, nil
	}

	data, err := c.fs.ReadFile(ctx, rel)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return protocol.CacheProbeResponse{Present: false}, nil
		}
		return protocol.CacheProbeResponse{Present: false}, &protocol.APIError{Code: protocol.CodeInternal, Message: "cache entry cannot be read"}
	}
	sum := sha256.Sum256(data)
	verified := hex.EncodeToString(sum[:]) == key.SHA256 && int64(len(data)) == info.Size()
	c.mu.Lock()
	c.memos[ck] = contentVerifyMemo{
		size:        int64(len(data)),
		modTimeNano: modNano,
		verified:    verified,
	}
	c.mu.Unlock()
	if !verified {
		return protocol.CacheProbeResponse{Present: false}, nil
	}
	sysCopy := system
	return protocol.CacheProbeResponse{
		Present: true,
		System:  &sysCopy,
		Content: &protocol.ContentIdentity{SHA256: key.SHA256, Size: int64(len(data)), Extension: key.Extension},
	}, nil
}

// Put streams, verifies SHA-256, enforces quota/LRU eviction, and commits content atomically.
func (c *ContentCache) Put(ctx context.Context, system protocol.System, content protocol.ContentIdentity, body io.Reader) (protocol.CacheUploadResponse, *protocol.APIError) {
	if c == nil || c.fs == nil {
		return protocol.CacheUploadResponse{}, &protocol.APIError{Code: protocol.CodeInternal, Message: "content cache unavailable"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := protocol.ValidateContentIdentity(content); err != nil || body == nil {
		return protocol.CacheUploadResponse{}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "content upload is invalid"}
	}
	rel, apiErr := c.relPath(system, content.Key())
	if apiErr != nil {
		return protocol.CacheUploadResponse{}, apiErr
	}
	select {
	case c.uploadGate <- struct{}{}:
		defer func() { <-c.uploadGate }()
	case <-ctx.Done():
		return protocol.CacheUploadResponse{}, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "content upload was canceled"}
	}
	if err := ctx.Err(); err != nil {
		return protocol.CacheUploadResponse{}, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "content upload was canceled"}
	}

	probe, pErr := c.Probe(ctx, system, content.Key())
	if pErr != nil {
		return protocol.CacheUploadResponse{}, pErr
	}
	if probe.Present && probe.Content != nil && probe.Content.Size == content.Size {
		return protocol.CacheUploadResponse{
			Result:  protocol.CacheUploadPresent,
			System:  system,
			Content: content,
		}, nil
	}

	// Ensure space fits content.Size before buffering the full payload.
	skipKey := contentCacheKey{system: system, sha256: content.SHA256, extension: content.Extension}
	if content.Size > c.maxBytes {
		return protocol.CacheUploadResponse{}, &protocol.APIError{Code: protocol.CodeCacheFull, Message: "content exceeds cache capacity"}
	}
	if apiErr := c.ensureCapacity(ctx, content.Size, skipKey); apiErr != nil {
		return protocol.CacheUploadResponse{}, apiErr
	}

	data, apiErr := readExactVerified(ctx, body, content.Size, content.SHA256)
	if apiErr != nil {
		return protocol.CacheUploadResponse{}, apiErr
	}

	if err := c.fs.WriteAtomic(ctx, rel, data); err != nil {
		return protocol.CacheUploadResponse{}, &protocol.APIError{Code: protocol.CodeInternal, Message: "content upload could not be stored"}
	}
	if info, err := c.fs.Stat(ctx, rel); err == nil {
		c.mu.Lock()
		c.memos[skipKey] = contentVerifyMemo{
			size:        content.Size,
			modTimeNano: info.ModTime().UnixNano(),
			verified:    true,
		}
		c.mu.Unlock()
	}
	return protocol.CacheUploadResponse{
		Result:  protocol.CacheUploadCreated,
		System:  system,
		Content: content,
	}, nil
}

func (c *ContentCache) ensureCapacity(ctx context.Context, need int64, skip contentCacheKey) *protocol.APIError {
	c.mu.Lock()
	defer c.mu.Unlock()
	items, used, apiErr := c.scanLocked(ctx)
	if apiErr != nil {
		return apiErr
	}
	var fsFree uint64
	hasFSStat := false
	if _, free, err := c.fs.StatFS(ctx); err == nil {
		fsFree = free
		hasFSStat = true
	}
	fits := func() bool {
		if used+need > c.maxBytes {
			return false
		}
		if hasFSStat {
			if fsFree < uint64(c.reserveBytes) {
				return false
			}
			if int64(fsFree)-c.reserveBytes < need {
				return false
			}
		}
		return true
	}
	if fits() {
		return nil
	}
	// Evict oldest entries first until the upload fits (never evict skip).
	candidates := make([]cacheDiskItem, 0, len(items))
	for _, it := range items {
		if it.key == skip {
			continue
		}
		candidates = append(candidates, it)
	}
	sort.Slice(candidates, func(i, j int) bool {
		if !candidates[i].modTime.Equal(candidates[j].modTime) {
			return candidates[i].modTime.Before(candidates[j].modTime)
		}
		return candidates[i].relPath < candidates[j].relPath
	})
	for _, victim := range candidates {
		if fits() {
			return nil
		}
		if err := c.fs.Remove(ctx, victim.relPath); err != nil {
			continue
		}
		delete(c.memos, victim.key)
		used -= victim.size
		if hasFSStat {
			fsFree += uint64(victim.size)
		}
	}
	if !fits() {
		return &protocol.APIError{Code: protocol.CodeCacheFull, Message: "target cache has insufficient safe capacity"}
	}
	return nil
}

func readExactVerified(ctx context.Context, body io.Reader, wantSize int64, wantSHA string) ([]byte, *protocol.APIError) {
	var buf bytes.Buffer
	if wantSize <= 8<<20 {
		buf.Grow(int(wantSize))
	}
	hasher := sha256.New()
	chunk := make([]byte, contentCacheChunkBytes)
	var total int64
	limited := io.LimitReader(body, wantSize+1)
	for {
		if err := ctx.Err(); err != nil {
			return nil, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "content upload was canceled"}
		}
		n, err := limited.Read(chunk)
		if n > 0 {
			total += int64(n)
			if total > wantSize {
				return nil, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "content upload exceeded declared size"}
			}
			_, _ = hasher.Write(chunk[:n])
			_, _ = buf.Write(chunk[:n])
		}
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "content upload read failed"}
		}
	}
	if total != wantSize {
		return nil, &protocol.APIError{Code: protocol.CodeTransferFailed, Message: "content upload ended before declared size"}
	}
	if hex.EncodeToString(hasher.Sum(nil)) != wantSHA {
		return nil, &protocol.APIError{Code: protocol.CodeDigestMismatch, Message: "content digest does not match its identity"}
	}
	return buf.Bytes(), nil
}

// LookupCachedIdentity checks launch-map.json and verifies the mapped cache entry exists.
func (c *ContentCache) LookupCachedIdentity(ctx context.Context, gameID string) (protocol.CachedIdentityResponse, *protocol.APIError) {
	if c == nil || c.fs == nil {
		return protocol.CachedIdentityResponse{Present: false}, &protocol.APIError{Code: protocol.CodeInternal, Message: "content cache unavailable"}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := protocol.ValidateGameID(gameID); err != nil {
		return protocol.CachedIdentityResponse{Present: false}, &protocol.APIError{Code: protocol.CodeBadRequest, Message: "game ID is invalid"}
	}
	raw, err := c.fs.ReadFile(ctx, path.Join(c.root, contentCacheLaunchMapFile))
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return protocol.CachedIdentityResponse{Present: false}, nil
		}
		return protocol.CachedIdentityResponse{Present: false}, nil
	}
	if len(raw) == 0 || len(raw) > maxContentLaunchMapBytes {
		return protocol.CachedIdentityResponse{Present: false}, nil
	}
	var lm contentLaunchMapFile
	if json.Unmarshal(raw, &lm) != nil || lm.Format != contentCacheLaunchMapFormat {
		return protocol.CachedIdentityResponse{Present: false}, nil
	}
	entry, ok := lm.Entries[gameID]
	if !ok || entry.GameID != gameID {
		return protocol.CachedIdentityResponse{Present: false}, nil
	}
	if protocol.ValidateSystem(entry.System) != nil || protocol.ValidateContentIdentity(entry.Content) != nil {
		return protocol.CachedIdentityResponse{Present: false}, nil
	}
	probe, apiErr := c.Probe(ctx, entry.System, entry.Content.Key())
	if apiErr != nil || !probe.Present || probe.Content == nil || probe.Content.Size != entry.Content.Size {
		return protocol.CachedIdentityResponse{Present: false}, nil
	}
	sysCopy := entry.System
	contentCopy := entry.Content
	return protocol.CachedIdentityResponse{
		Present: true,
		GameID:  gameID,
		System:  &sysCopy,
		Content: &contentCopy,
	}, nil
}
