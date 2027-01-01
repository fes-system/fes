package catalogpublish

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/corepackage"
)

var blobExtRE = regexp.MustCompile(`^\.[a-z0-9]{1,8}$`)

func normalizeMediaProfile(m MediaProfileSpec) corecatalog.MediaProfileV2 {
	ext := make([]string, len(m.Extensions))
	copy(ext, m.Extensions)
	fw := make([]string, len(m.FirmwareRequired))
	copy(fw, m.FirmwareRequired)
	dirs := make([]string, len(m.SuggestedFolders))
	copy(dirs, m.SuggestedFolders)
	return corecatalog.MediaProfileV2{
		Extensions:       ext,
		RequiresMedia:    m.RequiresMedia,
		SystemMenuLabel:  strings.TrimSpace(m.SystemMenuLabel),
		SupportsSaves:    m.SupportsSaves,
		FirmwareRequired: fw,
		FirmwareFile:     strings.TrimSpace(m.FirmwareFile),
		SuggestedFolders: dirs,
	}
}

// A nightly can keep the previously qualified package for one board.
// Check what each selected shell can do before offering the notebook or tape.
func checkC64Media(d corepackage.Descriptor, media corecatalog.MediaProfileV2, p *corecatalog.PresentationV2) error {
	if d.Core.ID != "fes.c64" {
		return nil
	}
	if p != nil && p.Shelf && !corepackage.DeclaresWritableC64Disk(d) {
		return fmt.Errorf("fes.c64 on %s needs fes.media.c64-disk-write for the disk shelf", d.Target.Platform)
	}
	tape := p != nil && strings.TrimSpace(p.Cassette) != ""
	for _, ext := range media.Extensions {
		tape = tape || strings.EqualFold(strings.TrimSpace(ext), ".tap")
	}
	if tape && !corepackage.DeclaresC64Tape(d) {
		return fmt.Errorf("fes.c64 on %s needs fes.media.c64-tape for cassette playback", d.Target.Platform)
	}
	return nil
}

func extractRequiredInterfaces(ifaces []corepackage.Interface) []corecatalog.InterfaceContract {
	out := make([]corecatalog.InterfaceContract, 0, len(ifaces))
	for _, iface := range ifaces {
		if iface.Required {
			out = append(out, corecatalog.InterfaceContract{
				ID:    iface.ID,
				Major: iface.Major,
				Minor: iface.Minor,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

func verifyContractSet(specIfaces []ContractSpec, descIfaces []corecatalog.InterfaceContract) error {
	want := make(map[corecatalog.InterfaceContract]bool, len(descIfaces))
	for _, iface := range descIfaces {
		want[iface] = true
	}
	seen := make(map[corecatalog.InterfaceContract]bool, len(specIfaces))
	for _, s := range specIfaces {
		c := corecatalog.InterfaceContract{ID: strings.TrimSpace(s.ID), Major: s.Major, Minor: s.Minor}
		if !want[c] {
			return fmt.Errorf("required_interface %s %d.%d does not match fcore descriptor", c.ID, c.Major, c.Minor)
		}
		seen[c] = true
	}
	if len(seen) != len(want) {
		return errors.New("required_interfaces set does not match fcore descriptor")
	}
	return nil
}

func matchOrDefault(field, specVal, actualVal string) (string, error) {
	s := strings.TrimSpace(specVal)
	a := strings.TrimSpace(actualVal)
	if s == "" {
		return a, nil
	}
	if a != "" && s != a {
		return "", fmt.Errorf("%s %q does not match artifact %q", field, s, a)
	}
	return s, nil
}

func normalizeBlobURLPrefix(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", nil
	}
	if strings.ContainsAny(s, "\x00\r\n\t ") || !strings.HasPrefix(s, "https://") {
		return "", errors.New("catalogpublish: blob_url_prefix must be an https:// URL")
	}
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return "", errors.New("catalogpublish: invalid blob_url_prefix URL")
	}
	return strings.TrimRight(s, "/"), nil
}

func sanitizeBlobExt(ext string) string {
	lower := strings.ToLower(strings.TrimSpace(ext))
	if blobExtRE.MatchString(lower) {
		return lower
	}
	return ""
}

func blobRelativePath(shaHex, ext string) string {
	return "blobs/sha256/" + shaHex[:2] + "/" + shaHex + ext
}

func nonEmptyStrings(in []string) []string {
	if len(in) == 0 {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func hashFile(path string, maxBytes int64) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, io.LimitReader(f, maxBytes+1))
	if err != nil {
		return "", 0, err
	}
	if n > maxBytes {
		return "", 0, fmt.Errorf("%s exceeds %d byte limit", path, maxBytes)
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func fileMatchesDigest(path, wantSHA string, wantSize int64) bool {
	info, err := os.Lstat(path)
	if err != nil || info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() != wantSize {
		return false
	}
	shaHex, n, err := hashFile(path, wantSize)
	return err == nil && n == wantSize && shaHex == wantSHA
}

func writeFileAtomic(dest string, data []byte, perm os.FileMode) error {
	return writeFileMode(dest, data, perm, false)
}

func writeFileExclusive(dest string, data []byte, perm os.FileMode) error {
	return writeFileMode(dest, data, perm, true)
}

func writeFileMode(dest string, data []byte, perm os.FileMode, exclusive bool) error {
	f, err := os.CreateTemp(filepath.Dir(dest), ".tmp-publish-*")
	if err != nil {
		return err
	}
	tmp := f.Name()
	removeTmp := true
	defer func() {
		if removeTmp {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Chmod(perm); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if exclusive {
		if err := os.Link(tmp, dest); err != nil {
			if errors.Is(err, os.ErrExist) {
				return fmt.Errorf("catalogpublish: refusing to overwrite existing file %s (pass --force to overwrite)", dest)
			}
			return err
		}
		// Keep removeTmp = true so the temporary link name is unlinked while dest stays.
		return nil
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	removeTmp = false
	return nil
}

func snapshotRegularFile(srcPath, tempDir string, maxBytes int64) (snapshotPath, shaHex string, size int64, err error) {
	info, err := os.Lstat(srcPath)
	if err != nil {
		return "", "", 0, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
		return "", "", 0, fmt.Errorf("%s must be a regular non-symlink file", srcPath)
	}
	if info.Size() < 1 || info.Size() > maxBytes {
		return "", "", 0, fmt.Errorf("%s size %d exceeds 1..%d limit", srcPath, info.Size(), maxBytes)
	}
	in, err := os.Open(srcPath)
	if err != nil {
		return "", "", 0, err
	}
	defer in.Close()

	out, err := os.CreateTemp(tempDir, "snapshot-*")
	if err != nil {
		return "", "", 0, err
	}
	tmpPath := out.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()

	h := sha256.New()
	n, copyErr := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, maxBytes+1))
	if copyErr == nil {
		copyErr = out.Sync()
	}
	closeErr := out.Close()
	if copyErr != nil {
		return "", "", 0, copyErr
	}
	if closeErr != nil {
		return "", "", 0, closeErr
	}
	if n < 1 || n > maxBytes {
		return "", "", 0, fmt.Errorf("%s size %d exceeds 1..%d limit", srcPath, n, maxBytes)
	}
	cleanup = false
	return tmpPath, hex.EncodeToString(h.Sum(nil)), n, nil
}

func copyFileAtomic(srcPath, dest, wantSHA string, wantSize int64, perm os.FileMode) error {
	in, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.CreateTemp(filepath.Dir(dest), ".tmp-blob-*")
	if err != nil {
		return err
	}
	tmp := out.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmp)
		}
	}()
	h := sha256.New()
	n, err := io.Copy(io.MultiWriter(out, h), io.LimitReader(in, wantSize+1))
	if err != nil {
		_ = out.Close()
		return err
	}
	if n != wantSize || (wantSHA != "" && hex.EncodeToString(h.Sum(nil)) != wantSHA) {
		_ = out.Close()
		return fmt.Errorf("catalogpublish: copied blob %s digest or size changed during publish", srcPath)
	}
	if err := out.Chmod(perm); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Sync(); err != nil {
		_ = out.Close()
		return err
	}
	if err := out.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dest); err != nil {
		return err
	}
	cleanup = false
	return nil
}
