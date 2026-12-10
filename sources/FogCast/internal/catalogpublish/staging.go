package catalogpublish

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/corecatalog"
)

func (p *publisher) stagePreviews(paths []string) ([]corecatalog.BlobRef, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	refs := make([]corecatalog.BlobRef, 0, len(paths))
	for i, rawPath := range paths {
		ref, err := p.stageSmallFileBlob(rawPath, maxPreviewBytes, "")
		if err != nil {
			return nil, fmt.Errorf("preview_images[%d]: %w", i, err)
		}
		refs = append(refs, ref)
	}
	return refs, nil
}

func (p *publisher) stageSmallFileBlob(rawPath string, maxBytes int64, forcedExt string) (corecatalog.BlobRef, error) {
	resolved := p.resolvePath(rawPath)
	data, err := readRegularBounded(resolved, maxBytes)
	if err != nil {
		return corecatalog.BlobRef{}, err
	}
	ext := forcedExt
	if ext == "" {
		ext = sanitizeBlobExt(filepath.Ext(resolved))
	}
	blob := p.stageBytesBlob(data, ext)
	return corecatalog.BlobRef{
		URL:    p.blobURL(blob.relPath),
		SHA256: blob.sha256,
		Size:   blob.size,
	}, nil
}

func (p *publisher) stageBytesBlob(data []byte, ext string) stagedBlob {
	sum := sha256.Sum256(data)
	shaHex := hex.EncodeToString(sum[:])
	rel := blobRelativePath(shaHex, ext)
	if existing, ok := p.blobs[rel]; ok {
		return existing
	}
	b := stagedBlob{
		relPath: rel,
		sha256:  shaHex,
		size:    int64(len(data)),
		data:    data,
	}
	p.blobs[rel] = b
	return b
}

func (p *publisher) stageSnapshotBlob(snapshotPath, shaHex string, size int64, ext string) stagedBlob {
	rel := blobRelativePath(shaHex, ext)
	if existing, ok := p.blobs[rel]; ok {
		return existing
	}
	b := stagedBlob{
		relPath: rel,
		sha256:  shaHex,
		size:    size,
		srcPath: snapshotPath,
	}
	p.blobs[rel] = b
	return b
}

func (p *publisher) publishGeneration(outDir, indexSHA string, canonical []byte, sig string) (written, reused int, err error) {
	sigBytes := []byte(sig + "\n")

	if err := checkNonSymlinkOutDir(outDir); err != nil {
		if info, statErr := os.Lstat(outDir); statErr == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 && p.feedMatchesExistingDir(outDir, canonical, sigBytes) {
			return 0, len(p.blobs), nil
		}
		return 0, 0, err
	}

	parentDir := filepath.Dir(outDir)
	if err := os.MkdirAll(parentDir, 0o755); err != nil {
		return 0, 0, err
	}
	genRootName := "." + filepath.Base(outDir) + ".generations"
	genRoot := filepath.Join(parentDir, genRootName)

	unlock, err := lockPublish(genRoot)
	if err != nil {
		return 0, 0, err
	}
	defer unlock()

	var prevDir string
	info, err := os.Lstat(outDir)
	switch {
	case err == nil && info.Mode()&os.ModeSymlink == 0:
		if info.IsDir() && p.feedMatchesExistingDir(outDir, canonical, sigBytes) {
			return 0, len(p.blobs), nil
		}
		return 0, 0, fmt.Errorf("catalogpublish: output path %s is an existing non-symlink directory; publish to a new or symlink-managed path for atomic index+signature updates", outDir)
	case err == nil && info.Mode()&os.ModeSymlink != 0:
		if resolved, evalErr := filepath.EvalSymlinks(outDir); evalErr == nil {
			if st, statErr := os.Stat(resolved); statErr == nil && st.IsDir() {
				prevDir = resolved
			}
		}
	case err != nil && !errors.Is(err, os.ErrNotExist):
		return 0, 0, err
	}

	if prevDir != "" && p.feedMatchesExistingDir(prevDir, canonical, sigBytes) {
		return 0, len(p.blobs), nil
	}

	// Keep an append-only content-addressed pool in genRoot/blobs so prior
	// blobs stay reachable at outDir/blobs/... even after newer generations
	// drop them from index.json.
	poolBlobs := filepath.Join(genRoot, "blobs")
	if prevDir != "" {
		if err := syncBlobTree(filepath.Join(prevDir, "blobs"), poolBlobs, false); err != nil {
			return 0, 0, err
		}
	}

	genDir, err := os.MkdirTemp(genRoot, "gen-"+indexSHA[:12]+"-")
	if err != nil {
		return 0, 0, err
	}
	cleanupGen := true
	defer func() {
		if cleanupGen {
			_ = os.RemoveAll(genDir)
		}
	}()
	if err := os.Chmod(genDir, 0o755); err != nil {
		return 0, 0, err
	}

	keys := make([]string, 0, len(p.blobs))
	for k := range p.blobs {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, rel := range keys {
		b := p.blobs[rel]
		poolDest := filepath.Join(genRoot, filepath.FromSlash(b.relPath))
		if err := os.MkdirAll(filepath.Dir(poolDest), 0o755); err != nil {
			return written, reused, err
		}
		if fileMatchesDigest(poolDest, b.sha256, b.size) {
			reused++
			continue
		}
		if b.srcPath != "" {
			if err := copyFileAtomic(b.srcPath, poolDest, b.sha256, b.size, 0o644); err != nil {
				return written, reused, err
			}
		} else {
			if err := writeFileAtomic(poolDest, b.data, 0o644); err != nil {
				return written, reused, err
			}
		}
		written++
	}

	if err := syncBlobTree(poolBlobs, filepath.Join(genDir, "blobs"), true); err != nil {
		return written, reused, err
	}

	if err := writeFileAtomic(filepath.Join(genDir, "index.json"), canonical, 0o644); err != nil {
		return written, reused, err
	}
	if err := writeFileAtomic(filepath.Join(genDir, "index.json.sig"), sigBytes, 0o644); err != nil {
		return written, reused, err
	}

	// Atomically swap the single directory symlink so readers never observe a
	// mismatched index.json and index.json.sig pair.
	relTarget := filepath.Join(genRootName, filepath.Base(genDir))
	tmpProbe, err := os.CreateTemp(parentDir, ".tmp-feed-link-*")
	if err != nil {
		return written, reused, err
	}
	tmpLink := tmpProbe.Name()
	_ = tmpProbe.Close()
	_ = os.Remove(tmpLink)
	defer os.Remove(tmpLink)

	if err := os.Symlink(relTarget, tmpLink); err != nil {
		return written, reused, err
	}
	if err := os.Rename(tmpLink, outDir); err != nil {
		return written, reused, err
	}
	cleanupGen = false

	pruneOldGenerations(genRoot, outDir, filepath.Base(genDir), filepath.Base(prevDir))
	return written, reused, nil
}

func checkNonSymlinkOutDir(outDir string) error {
	info, err := os.Lstat(outDir)
	if errors.Is(err, os.ErrNotExist) || (err == nil && info.Mode()&os.ModeSymlink != 0) {
		return nil
	}
	if err != nil {
		return err
	}
	return fmt.Errorf("catalogpublish: output path %s is an existing non-symlink directory; publish to a new or symlink-managed path for atomic index+signature updates", outDir)
}

func syncBlobTree(srcRoot, dstRoot string, overwrite bool) error {
	info, err := os.Lstat(srcRoot)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("catalogpublish: blob root %s is not a regular directory", srcRoot)
	}
	return filepath.WalkDir(srcRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if d.Type()&os.ModeSymlink != 0 {
			return nil
		}
		rel, err := filepath.Rel(srcRoot, path)
		if err != nil {
			return err
		}
		if d.IsDir() {
			return os.MkdirAll(filepath.Join(dstRoot, rel), 0o755)
		}
		st, err := d.Info()
		if err != nil || !st.Mode().IsRegular() {
			return err
		}
		dst := filepath.Join(dstRoot, rel)
		if !overwrite {
			if _, statErr := os.Lstat(dst); statErr == nil {
				return nil
			}
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if linkErr := os.Link(path, dst); linkErr == nil {
			return nil
		}
		return copyFileAtomic(path, dst, "", st.Size(), 0o644)
	})
}

func (p *publisher) feedMatchesExistingDir(dir string, wantIndex, wantSig []byte) bool {
	gotIndex, err := readRegularBounded(filepath.Join(dir, "index.json"), corecatalog.MaxIndexV2Size)
	if err != nil || !bytes.Equal(gotIndex, wantIndex) {
		return false
	}
	gotSig, err := readRegularBounded(filepath.Join(dir, "index.json.sig"), maxSigBytes)
	if err != nil || !bytes.Equal(gotSig, wantSig) {
		return false
	}
	for _, b := range p.blobs {
		if !fileMatchesDigest(filepath.Join(dir, filepath.FromSlash(b.relPath)), b.sha256, b.size) {
			return false
		}
	}
	return true
}

func pruneOldGenerations(genRoot, outDir, keepCurrent, keepPrev string) {
	keepLive := ""
	if target, err := os.Readlink(outDir); err == nil {
		keepLive = filepath.Base(target)
	}
	entries, err := os.ReadDir(genRoot)
	if err != nil {
		return
	}
	for _, entry := range entries {
		name := entry.Name()
		if !entry.IsDir() || !strings.HasPrefix(name, "gen-") {
			continue
		}
		if name == keepCurrent || name == keepLive || (keepPrev != "" && name == keepPrev) {
			continue
		}
		_ = os.RemoveAll(filepath.Join(genRoot, name))
	}
}

func (p *publisher) resolvePath(raw string) string {
	s := strings.TrimSpace(raw)
	if filepath.IsAbs(s) {
		return s
	}
	return filepath.Join(p.baseDir, filepath.FromSlash(s))
}

func (p *publisher) blobURL(relPath string) string {
	if p.blobURLPrefix == "" {
		return relPath
	}
	return p.blobURLPrefix + "/" + relPath
}
