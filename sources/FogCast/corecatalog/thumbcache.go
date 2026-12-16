package corecatalog

import (
	"fmt"
	"image"
	"image/draw"
	"image/png"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

const (
	DefaultThumbnailCacheMaxBytes int64         = 128 << 20
	DefaultThumbnailCacheMaxAge   time.Duration = 24 * time.Hour
)

var validThumbHandleRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// ThumbnailCache stores pre-scaled cover artwork PNGs under <Dir>/thumbnails
// and shares corecatalog.PruneCache LRU eviction across catalog blobs/thumbs.
// MaxAge bounds how long handle-keyed entries are served without refreshing
// from the host when content behind a stable artwork handle changes.
type ThumbnailCache struct {
	Dir      string
	MaxBytes int64
	MaxAge   time.Duration
	now      func() time.Time
}

func NewThumbnailCache(cacheRoot string, maxBytes int64) *ThumbnailCache {
	if maxBytes == 0 {
		maxBytes = DefaultThumbnailCacheMaxBytes
	}
	return &ThumbnailCache{
		Dir:      cacheRoot,
		MaxBytes: maxBytes,
		MaxAge:   DefaultThumbnailCacheMaxAge,
	}
}

func (c *ThumbnailCache) clock() time.Time {
	if c != nil && c.now != nil {
		return c.now()
	}
	return time.Now()
}

func (c *ThumbnailCache) thumbFileName(handle string, maxW, maxH int) (string, error) {
	if c == nil || c.Dir == "" {
		return "", fmt.Errorf("thumbnail cache directory is required")
	}
	if !validThumbHandleRE.MatchString(handle) {
		return "", fmt.Errorf("invalid thumbnail handle %q", handle)
	}
	if maxW <= 0 || maxH <= 0 {
		return "", fmt.Errorf("thumbnail bounds must be positive (%dx%d)", maxW, maxH)
	}
	return fmt.Sprintf("%s_%dx%d.png", handle, maxW, maxH), nil
}

func (c *ThumbnailCache) thumbPath(handle string, maxW, maxH int) (string, error) {
	name, err := c.thumbFileName(handle, maxW, maxH)
	if err != nil {
		return "", err
	}
	return filepath.Join(c.Dir, "thumbnails", name), nil
}

func (c *ThumbnailCache) ttlPath(handle string, maxW, maxH int) (string, error) {
	name, err := c.thumbFileName(handle, maxW, maxH)
	if err != nil {
		return "", err
	}
	return filepath.Join(c.Dir, "thumb-ttl", name+".ttl"), nil
}

// Get loads a cached pre-scaled thumbnail, refreshes its mtime for LRU when
// doing so cannot extend expiry, and deletes corrupt or expired files cleanly.
func (c *ThumbnailCache) Get(handle string, maxW, maxH int) (*image.RGBA, bool) {
	path, err := c.thumbPath(handle, maxW, maxH)
	if err != nil {
		return nil, false
	}
	ttlPath, _ := c.ttlPath(handle, maxW, maxH)
	now := c.clock()
	refreshLRU := true
	if c.MaxAge > 0 {
		var createdAt time.Time
		if ttlInfo, err := os.Stat(ttlPath); err == nil {
			createdAt = ttlInfo.ModTime()
		} else if pngInfo, err := os.Stat(path); err == nil {
			createdAt = pngInfo.ModTime()
			// Without a TTL sidecar, the PNG mtime is the expiry timestamp.
			// Preserve it so cache hits cannot extend the entry's lifetime.
			refreshLRU = false
		} else {
			return nil, false
		}
		if now.Sub(createdAt) >= c.MaxAge {
			_ = os.Remove(path)
			if ttlPath != "" {
				_ = os.Remove(ttlPath)
			}
			return nil, false
		}
	}
	f, err := os.Open(path)
	if err != nil {
		if ttlPath != "" {
			_ = os.Remove(ttlPath)
		}
		return nil, false
	}
	img, err := png.Decode(f)
	_ = f.Close()
	if err != nil {
		_ = os.Remove(path)
		if ttlPath != "" {
			_ = os.Remove(ttlPath)
		}
		return nil, false
	}
	if refreshLRU {
		_ = os.Chtimes(path, now, now)
	}
	return toRGBA(img), true
}

// Put downscales src preserving aspect ratio to fit within maxW×maxH (without
// upscaling smaller images), writes atomically into <Dir>/thumbnails, and
// triggers LRU cache pruning when MaxBytes > 0.
func (c *ThumbnailCache) Put(handle string, maxW, maxH int, src image.Image) (*image.RGBA, error) {
	if src == nil {
		return nil, fmt.Errorf("thumbnail source image is nil")
	}
	dstPath, err := c.thumbPath(handle, maxW, maxH)
	if err != nil {
		return nil, err
	}
	scaled := downscaleAspect(src, maxW, maxH)
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o755); err != nil {
		return nil, fmt.Errorf("create thumbnail dir: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dstPath), ".thumb-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("create thumbnail temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = tmp.Close()
			_ = os.Remove(tmpName)
		}
	}()
	if err := png.Encode(tmp, scaled); err != nil {
		return nil, fmt.Errorf("encode thumbnail png: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return nil, fmt.Errorf("close thumbnail temp file: %w", err)
	}
	if err := os.Rename(tmpName, dstPath); err != nil {
		return nil, fmt.Errorf("commit thumbnail file: %w", err)
	}
	cleanup = false
	now := c.clock()
	_ = os.Chtimes(dstPath, now, now)
	if c.MaxAge > 0 {
		if ttlPath, ttlErr := c.ttlPath(handle, maxW, maxH); ttlErr == nil {
			if os.MkdirAll(filepath.Dir(ttlPath), 0o755) == nil {
				if os.WriteFile(ttlPath, nil, 0o644) == nil {
					_ = os.Chtimes(ttlPath, now, now)
				}
			}
		}
	}
	if c.MaxBytes > 0 {
		if _, err := PruneCache(c.Dir, c.MaxBytes); err != nil {
			return nil, fmt.Errorf("prune thumbnail cache: %w", err)
		}
	}
	return scaled, nil
}

// DownscaleThumbnail downscales src preserving aspect ratio to fit within
// maxW×maxH without upscaling smaller images.
func DownscaleThumbnail(src image.Image, maxW, maxH int) *image.RGBA {
	if src == nil || maxW <= 0 || maxH <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	return downscaleAspect(src, maxW, maxH)
}

func downscaleAspect(src image.Image, maxW, maxH int) *image.RGBA {
	b := src.Bounds()
	sw, sh := b.Dx(), b.Dy()
	if sw <= 0 || sh <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	if sw <= maxW && sh <= maxH {
		return toRGBA(src)
	}
	dw, dh := sw, sh
	if sw*maxH > sh*maxW {
		dw = maxW
		dh = max(1, (sh*maxW)/sw)
	} else {
		dh = maxH
		dw = max(1, (sw*maxH)/sh)
	}
	rgbaSrc := toRGBA(src)
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for dy := 0; dy < dh; dy++ {
		sy0 := (dy * sh) / dh
		sy1 := ((dy + 1) * sh) / dh
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for dx := 0; dx < dw; dx++ {
			sx0 := (dx * sw) / dw
			sx1 := ((dx + 1) * sw) / dw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var r, g, bl, a uint32
			var count uint32
			for sy := sy0; sy < sy1; sy++ {
				rowOff := (rgbaSrc.Rect.Min.Y + sy - rgbaSrc.Rect.Min.Y) * rgbaSrc.Stride
				for sx := sx0; sx < sx1; sx++ {
					off := rowOff + sx*4
					r += uint32(rgbaSrc.Pix[off])
					g += uint32(rgbaSrc.Pix[off+1])
					bl += uint32(rgbaSrc.Pix[off+2])
					a += uint32(rgbaSrc.Pix[off+3])
					count++
				}
			}
			dOff := dy*dst.Stride + dx*4
			dst.Pix[dOff] = uint8(r / count)
			dst.Pix[dOff+1] = uint8(g / count)
			dst.Pix[dOff+2] = uint8(bl / count)
			dst.Pix[dOff+3] = uint8(a / count)
		}
	}
	return dst
}

func toRGBA(src image.Image) *image.RGBA {
	if rgba, ok := src.(*image.RGBA); ok {
		return rgba
	}
	b := src.Bounds()
	out := image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
	draw.Draw(out, out.Bounds(), src, b.Min, draw.Src)
	return out
}
