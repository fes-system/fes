package catalog

import (
	"archive/zip"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"strings"

	"github.com/fes-system/fes/sources/software/model3"
	"github.com/fes-system/fes/sources/software/protocol"
)

// IsModel3Set reports whether name is a .zip named after a supported Sega
// Model 3 Step 1.0 MAME ROM set.
func IsModel3Set(name string) bool {
	return strings.EqualFold(path.Ext(name), ".zip") && model3.LookupSet(name) != nil
}

func model3SetCandidate(system protocol.System, name string) *model3.Set {
	if system != protocol.Model3Platform || !strings.EqualFold(path.Ext(name), ".zip") {
		return nil
	}
	return model3.LookupSet(name)
}

func classifyModel3Set(source io.ReaderAt, sourceSize int64, candidate *Candidate) {
	if _, err := zip.NewReader(source, sourceSize); err != nil {
		invalidateZIP(candidate, reasonZIPCorrupt)
	}
}

// OpenModel3 opens a Model 3 Step 1.0 MAME set zip (and its optional split
// parent zip in the same directory) and emits a validated, content-addressed
// FESM3R1 stream ready to stage onto DE25 LPDDR4 Bank B.
func OpenModel3(ctx context.Context, libraryRoot, relPath string) (_ *PceCDImage, resultErr error) {
	if !IsModel3Set(relPath) {
		return nil, errors.New("unsupported Sega Model 3 ROM set")
	}
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.OpenRoot(path.Dir(relPath))
	if err != nil {
		return nil, err
	}
	defer dir.Close()

	var opened []*os.File
	defer func() {
		for _, f := range opened {
			_ = f.Close()
		}
	}()
	openZip := func(file string) (*zip.Reader, error) {
		f, err := dir.Open(file)
		if err != nil {
			return nil, err
		}
		info, err := f.Stat()
		if err == nil && !info.Mode().IsRegular() {
			err = fmt.Errorf("%s is not a regular file", file)
		}
		var zr *zip.Reader
		if err == nil {
			zr, err = zip.NewReader(f, info.Size())
			if err != nil {
				err = fmt.Errorf("%s: %w", file, err)
			}
		}
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		opened = append(opened, f)
		return zr, nil
	}

	set := model3.LookupSet(relPath)
	own, err := openZip(path.Base(relPath))
	if err != nil {
		return nil, err
	}
	archives := []*zip.Reader{own}
	built, err := set.BuildFromZIPs(ctx, archives)
	if err != nil && set.Parent != "" {
		parent, perr := openZip(set.Parent + ".zip")
		if perr != nil && !errors.Is(perr, os.ErrNotExist) {
			return nil, perr
		}
		if parent != nil {
			archives = append(archives, parent)
			built, err = set.BuildFromZIPs(ctx, archives)
		}
	}
	if err != nil {
		return nil, err
	}
	if !protocol.AdmitModel3Size(built.Size) {
		return nil, fmt.Errorf("model3 stream size %d is invalid", built.Size)
	}
	image := &PceCDImage{Size: built.Size}
	return hashDisc(ctx, image, func() io.Reader {
		parts := make([]io.Reader, 0, 1+len(built.Sections))
		parts = append(parts, bytes.NewReader(built.Header))
		for _, sec := range built.Sections {
			parts = append(parts, bytes.NewReader(sec))
		}
		return io.MultiReader(parts...)
	})
}
