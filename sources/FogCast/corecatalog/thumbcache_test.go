package corecatalog

import (
	"image"
	"image/color"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func solidRectImage(w, h int, c color.RGBA) *image.RGBA {
	im := image.NewRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			im.SetRGBA(x, y, c)
		}
	}
	return im
}

func TestThumbnailCacheDownscalesHitsHealsAndPrunesLRU(t *testing.T) {
	dir := t.TempDir()
	cache := NewThumbnailCache(dir, 0)

	// Aspect-preserving downscale: 800x400 into 200x200 -> 200x100.
	wide := solidRectImage(800, 400, color.RGBA{R: 35, G: 90, B: 70, A: 255})
	scaled, err := cache.Put("cover_alpha", 200, 200, wide)
	if err != nil {
		t.Fatal(err)
	}
	if scaled.Bounds().Dx() != 200 || scaled.Bounds().Dy() != 100 {
		t.Fatalf("scaled dims = %dx%d, want 200x100", scaled.Bounds().Dx(), scaled.Bounds().Dy())
	}

	got, ok := cache.Get("cover_alpha", 200, 200)
	if !ok || got.Bounds().Dx() != 200 || got.Bounds().Dy() != 100 {
		t.Fatalf("cache.Get = ok=%v bounds=%v", ok, got)
	}

	// Corrupt cache file self-heals on Get.
	corruptPath := filepath.Join(dir, "thumbnails", "cover_alpha_200x200.png")
	if err := os.WriteFile(corruptPath, []byte("not-a-png"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := cache.Get("cover_alpha", 200, 200); ok {
		t.Fatal("expected corrupt png to fail Get")
	}
	if _, err := os.Stat(corruptPath); !os.IsNotExist(err) {
		t.Fatalf("expected corrupt file removal, stat err = %v", err)
	}

	// LRU pruning under tight MaxBytes.
	tightDir := t.TempDir()
	a := solidRectImage(160, 160, color.RGBA{R: 10, G: 20, B: 30, A: 255})
	b := solidRectImage(160, 160, color.RGBA{R: 40, G: 50, B: 60, A: 255})
	for i := 0; i < len(a.Pix); i += 4 {
		a.Pix[i] = uint8(i)
		b.Pix[i+1] = uint8(i * 3)
	}
	unbounded := NewThumbnailCache(tightDir, -1)
	if _, err := unbounded.Put("oldest", 160, 160, a); err != nil {
		t.Fatal(err)
	}
	oldPath := filepath.Join(tightDir, "thumbnails", "oldest_160x160.png")
	past := time.Now().Add(-10 * time.Minute)
	if err := os.Chtimes(oldPath, past, past); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(oldPath)
	if err != nil {
		t.Fatal(err)
	}

	// Cap at exact size of one file so adding "newest" evicts "oldest".
	tight := NewThumbnailCache(tightDir, info.Size()+32)
	if _, err := tight.Put("newest", 160, 160, b); err != nil {
		t.Fatal(err)
	}
	if _, ok := tight.Get("oldest", 160, 160); ok {
		t.Fatal("expected oldest thumbnail to be pruned by LRU")
	}
	if _, err := os.Stat(filepath.Join(tightDir, "thumb-ttl", "oldest_160x160.png.ttl")); !os.IsNotExist(err) {
		t.Fatalf("expected oldest TTL sidecar to be pruned on LRU eviction, stat err = %v", err)
	}
	if _, ok := tight.Get("newest", 160, 160); !ok {
		t.Fatal("expected newest thumbnail to remain cached")
	}
	if _, err := os.Stat(filepath.Join(tightDir, "thumb-ttl", "newest_160x160.png.ttl")); err != nil {
		t.Fatalf("expected newest TTL sidecar to remain cached, stat err = %v", err)
	}
}

func TestThumbnailCacheExpiresAfterMaxAgeWithoutSlidingOnReads(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cache := NewThumbnailCache(dir, 0)
	cache.MaxAge = time.Hour
	cache.now = func() time.Time { return now }

	img := solidRectImage(64, 64, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	if _, err := cache.Put("cover_ttl", 256, 320, img); err != nil {
		t.Fatal(err)
	}

	// Hit at +45m refreshes LRU mtime on the PNG without extending creation TTL.
	now = now.Add(45 * time.Minute)
	if _, ok := cache.Get("cover_ttl", 256, 320); !ok {
		t.Fatal("expected hit before MaxAge")
	}

	// At +61m total (only 16m after last Get), TTL has expired so Get evicts the entry.
	now = now.Add(16 * time.Minute)
	if _, ok := cache.Get("cover_ttl", 256, 320); ok {
		t.Fatal("expected stale thumbnail to expire after MaxAge even with intermediate reads")
	}
	if _, err := os.Stat(filepath.Join(dir, "thumbnails", "cover_ttl_256x320.png")); !os.IsNotExist(err) {
		t.Fatalf("expected expired thumbnail to be removed, stat err = %v", err)
	}
}

func TestThumbnailCacheExpiresSidecarlessEntriesWithoutSlidingOnReads(t *testing.T) {
	dir := t.TempDir()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cache := NewThumbnailCache(dir, 0)
	cache.MaxAge = time.Hour
	cache.now = func() time.Time { return now }

	img := solidRectImage(64, 64, color.RGBA{R: 12, G: 34, B: 56, A: 255})
	if _, err := cache.Put("cover_legacy_ttl", 256, 320, img); err != nil {
		t.Fatal(err)
	}
	ttlPath, err := cache.ttlPath("cover_legacy_ttl", 256, 320)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(ttlPath); err != nil {
		t.Fatal(err)
	}

	// A sidecarless entry uses the PNG mtime as its creation time. A hit must
	// not refresh that timestamp and make the entry live indefinitely.
	now = now.Add(45 * time.Minute)
	if _, ok := cache.Get("cover_legacy_ttl", 256, 320); !ok {
		t.Fatal("expected sidecarless entry to hit before MaxAge")
	}

	now = now.Add(16 * time.Minute)
	if _, ok := cache.Get("cover_legacy_ttl", 256, 320); ok {
		t.Fatal("expected sidecarless entry to expire after MaxAge despite an intermediate read")
	}
	pngPath, err := cache.thumbPath("cover_legacy_ttl", 256, 320)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(pngPath); !os.IsNotExist(err) {
		t.Fatalf("expected expired sidecarless thumbnail to be removed, stat err = %v", err)
	}
}
