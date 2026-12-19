// Package objectarchive packs and unpacks the small file objects the
// catalog serves beside cores (firmware, disks, starter games): a plain,
// deterministic tar of a few regular files with simple names, unpacked into
// a fresh directory.
package objectarchive

import (
	"archive/tar"
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"
)

// File is one member of an object archive.
type File struct {
	Name string
	Data []byte
}

// NameRE is the only member name an archive may hold: one path element,
// no leading dot.
var NameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

// Pack writes files, in order, as a USTAR archive with fixed modes and
// times, so the same object always packs to the same bytes.
func Pack(files []File) ([]byte, error) {
	var buf bytes.Buffer
	w := tar.NewWriter(&buf)
	for _, f := range files {
		if !NameRE.MatchString(f.Name) {
			return nil, fmt.Errorf("archive member %q is not allowed", f.Name)
		}
		hdr := &tar.Header{Typeflag: tar.TypeReg, Name: f.Name, Mode: 0o644, Size: int64(len(f.Data)), ModTime: time.Unix(0, 0), Format: tar.FormatUSTAR}
		if err := w.WriteHeader(hdr); err != nil {
			return nil, err
		}
		if _, err := w.Write(f.Data); err != nil {
			return nil, err
		}
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// Limits bounds an archive being unpacked.
type Limits struct {
	// Total bounds the archive's bytes.
	Total int64
	// Members bounds how many files it holds.
	Members int
	// Member is the largest a member called name may be.
	Member func(name string) int64
}

// Extract unpacks data into dir, which must not exist yet, and returns the
// member names in archive order. Only regular files with NameRE names, each
// once, are allowed. On any error dir is removed.
func Extract(data []byte, dir string, limits Limits) (names []string, err error) {
	if int64(len(data)) > limits.Total {
		return nil, errors.New("archive is too large")
	}
	if err := os.Mkdir(dir, 0o755); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			os.RemoveAll(dir)
		}
	}()
	r := tar.NewReader(bytes.NewReader(data))
	seen := map[string]bool{}
	for {
		hdr, err := r.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read archive: %w", err)
		}
		if hdr.Typeflag != tar.TypeReg || !NameRE.MatchString(hdr.Name) || seen[hdr.Name] || len(seen) == limits.Members {
			return nil, fmt.Errorf("archive member %q is not allowed", hdr.Name)
		}
		if hdr.Size < 0 || hdr.Size > limits.Member(hdr.Name) {
			return nil, fmt.Errorf("archive member %q is too large", hdr.Name)
		}
		seen[hdr.Name] = true
		body, err := io.ReadAll(io.LimitReader(r, hdr.Size+1))
		if err != nil || int64(len(body)) != hdr.Size {
			return nil, fmt.Errorf("read archive member %q: %v", hdr.Name, err)
		}
		if err := os.WriteFile(filepath.Join(dir, hdr.Name), body, 0o644); err != nil {
			return nil, err
		}
		names = append(names, hdr.Name)
	}
	return names, nil
}
