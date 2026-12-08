package appliance

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	release "github.com/fes-system/fes/sources/software/appliance"
)

type diskKeptImages struct {
	Format int      `json:"format"`
	Images []string `json:"images"`
}

func (s *Store) readKeptImages() ([]string, bool, error) {
	f, e := regularOpen(filepath.Join(s.root, KeptImagesFilename))
	if errors.Is(e, os.ErrNotExist) {
		return nil, false, nil
	}
	if e != nil {
		return nil, false, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 8193))
	if e != nil {
		return nil, false, e
	}
	if len(b) > 8192 {
		return nil, true, nil
	}
	var env envelope
	if e = json.Unmarshal(b, &env); e != nil {
		return nil, true, nil
	}
	sum := fmt.Sprintf("%x", sha256.Sum256(env.Payload))
	if sum != env.SHA256 {
		return nil, true, nil
	}
	var kept diskKeptImages
	if e = json.Unmarshal(env.Payload, &kept); e != nil {
		return nil, true, nil
	}
	canonical, e := json.Marshal(kept)
	if e != nil || !bytes.Equal(canonical, env.Payload) {
		return nil, true, nil
	}
	canonical, e = json.Marshal(env)
	if e != nil || !bytes.Equal(canonical, bytes.TrimSpace(b)) {
		return nil, true, nil
	}
	if kept.Format != 1 || kept.Images == nil {
		return nil, true, nil
	}
	for i, h := range kept.Images {
		if !release.ValidHash(h) || (i > 0 && kept.Images[i-1] >= h) {
			return nil, true, nil
		}
	}
	return kept.Images, false, nil
}

func (s *Store) writeKeptImages(hashes []string) error {
	normalized := make([]string, 0, len(hashes))
	seen := make(map[string]struct{}, len(hashes))
	for _, h := range hashes {
		if !release.ValidHash(h) {
			return errors.New("invalid image hash")
		}
		if _, ok := seen[h]; ok {
			continue
		}
		seen[h] = struct{}{}
		normalized = append(normalized, h)
	}
	sort.Strings(normalized)
	b, e := json.Marshal(diskKeptImages{Format: 1, Images: normalized})
	if e != nil {
		return e
	}
	out, e := json.Marshal(envelope{Payload: b, SHA256: fmt.Sprintf("%x", sha256.Sum256(b))})
	if e != nil {
		return e
	}
	out = append(out, '\n')
	if len(out) > 8192 {
		return errors.New("kept release list exceeds maximum size")
	}
	return atomicWriteWithSync(filepath.Join(s.root, KeptImagesFilename), out, s.syncFile, s.syncDirectory)
}

// KeepImageContext records hash in kept.json so automatic retention and
// explicit deletion preserve the image across updates and rollbacks.
func (s *Store) KeepImageContext(ctx context.Context, hash string) error {
	if !release.ValidHash(hash) {
		return errors.New("invalid image hash")
	}
	unlock, e := s.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	_, corrupt, e := s.readState()
	if e != nil {
		return e
	}
	if corrupt {
		return ErrCorruptState
	}
	kept, keptCorrupt, e := s.readKeptImages()
	if e != nil {
		return e
	}
	if keptCorrupt {
		return ErrCorruptKeptImages
	}
	imagePath, _ := s.ImagePath(hash)
	info, e := os.Lstat(imagePath)
	if errors.Is(e, os.ErrNotExist) {
		return ErrImageNotFound
	}
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() {
		return errors.New("release file is not regular")
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	for _, existing := range kept {
		if existing == hash {
			return nil
		}
	}
	updated := append(append([]string(nil), kept...), hash)
	return s.writeKeptImages(updated)
}

// UnkeepImageContext removes hash from kept.json without deleting the image file.
func (s *Store) UnkeepImageContext(ctx context.Context, hash string) error {
	if !release.ValidHash(hash) {
		return errors.New("invalid image hash")
	}
	unlock, e := s.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	_, corrupt, e := s.readState()
	if e != nil {
		return e
	}
	if corrupt {
		return ErrCorruptState
	}
	kept, keptCorrupt, e := s.readKeptImages()
	if e != nil {
		return e
	}
	if keptCorrupt {
		return ErrCorruptKeptImages
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	found := false
	remaining := make([]string, 0, len(kept))
	for _, existing := range kept {
		if existing == hash {
			found = true
			continue
		}
		remaining = append(remaining, existing)
	}
	if !found {
		return nil
	}
	return s.writeKeptImages(remaining)
}

// DeleteImageContext removes an unprotected published release image, its
// manifest, and any staged splash sidecars. Protected images fail closed with
// ErrImageProtected.
func (s *Store) DeleteImageContext(ctx context.Context, hash string) error {
	if !release.ValidHash(hash) {
		return errors.New("invalid image hash")
	}
	unlock, e := s.lock(ctx)
	if e != nil {
		return e
	}
	defer unlock()
	if e = ctx.Err(); e != nil {
		return e
	}
	reasons, e := s.protectedImageReasons()
	if e != nil {
		return e
	}
	if r, protected := reasons[hash]; protected {
		return fmt.Errorf("%w (%s)", ErrImageProtected, strings.Join(r, ", "))
	}
	imagePath, _ := s.ImagePath(hash)
	info, e := os.Lstat(imagePath)
	if errors.Is(e, os.ErrNotExist) {
		return ErrImageNotFound
	}
	if e != nil {
		return e
	}
	if !info.Mode().IsRegular() {
		return errors.New("release file is not regular")
	}
	if e = ctx.Err(); e != nil {
		return e
	}
	return s.removePublishedImage(hash)
}

// ImagesContext lists published regular images in the release store together
// with their protection status and reasons.
func (s *Store) ImagesContext(ctx context.Context) ([]release.StoredImage, error) {
	unlock, e := s.lock(ctx)
	if e != nil {
		return nil, e
	}
	defer unlock()
	if e = ctx.Err(); e != nil {
		return nil, e
	}
	reasons, e := s.protectedImageReasons()
	if e != nil {
		return nil, e
	}
	entries, e := os.ReadDir(filepath.Join(s.root, "images"))
	if e != nil {
		return nil, e
	}
	images := make([]release.StoredImage, 0, len(entries))
	for _, entry := range entries {
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		hash, ok := publishedImageHash(entry.Name())
		if !ok {
			continue
		}
		info, err := os.Lstat(filepath.Join(s.root, "images", entry.Name()))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if !info.Mode().IsRegular() {
			continue
		}
		imageReasons := append([]string(nil), reasons[hash]...)
		kept := false
		for _, reason := range imageReasons {
			if reason == "kept" {
				kept = true
				break
			}
		}
		images = append(images, release.StoredImage{
			ImageSHA256:       hash,
			ImageSize:         info.Size(),
			Version:           s.storedImageVersion(hash),
			Kept:              kept,
			Protected:         len(imageReasons) > 0,
			ProtectionReasons: imageReasons,
		})
	}
	sort.Slice(images, func(i, j int) bool {
		return images[i].ImageSHA256 < images[j].ImageSHA256
	})
	return images, nil
}

func (s *Store) storedImageVersion(hash string) string {
	if hash == s.factory.ImageSHA256 {
		return s.factory.Version
	}
	f, err := regularOpen(filepath.Join(s.root, "manifests", hash+".json"))
	if err != nil {
		return ""
	}
	defer f.Close()
	m, _, err := release.DecodeManifestForBoard(f, s.factory.Board)
	if err != nil {
		return ""
	}
	return m.Version
}
