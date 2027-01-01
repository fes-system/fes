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

// SplitModel3Path parses either a standalone Model 3 set zip path
// ("vf3.zip", "subdir/vf3tb.zip") or a merged clone selector
// ("vf3.zip#vf3tb", "vs2.zip#vs215", "subdir/bassdx.zip#getbassur"). For merged
// selectors, clone must list the parent zip's base name as its Parent (which may
// be an unsupported Step 2.0 merged container such as "von2.zip").
func SplitModel3Path(relPath string) (string, *model3.Set) {
	zipRel, cloneName, hasClone := strings.Cut(relPath, "#")
	if !strings.EqualFold(path.Ext(zipRel), ".zip") {
		return "", nil
	}
	if !hasClone {
		parent := model3.LookupSet(zipRel)
		if parent == nil {
			return "", nil
		}
		return zipRel, parent
	}
	if cloneName == "" || strings.ContainsAny(cloneName, "#/") {
		return "", nil
	}
	parentBase := strings.TrimSuffix(path.Base(zipRel), path.Ext(zipRel))
	clone := model3.LookupSet(cloneName)
	if clone == nil || clone.Parent == "" || !strings.EqualFold(clone.Parent, parentBase) {
		return "", nil
	}
	return zipRel, clone
}

// IsModel3Set reports whether name refers to a supported Sega Model 3
// MAME ROM set (standalone .zip or merged <parent>.zip#<clone> selector).
func IsModel3Set(name string) bool {
	_, set := SplitModel3Path(name)
	return set != nil
}

// HoldsModel3 reports whether the games folders of system can hold Model 3
// sets: their own, and the arcade ones, since a MAME collection keeps them
// among its other zips. Model 3's games keep their own system there.
func HoldsModel3(system protocol.System) bool {
	return system == protocol.Model3Platform || system == protocol.ArcadePlatform
}

// holdsGamesOf reports whether a scan of root may list games of system.
func (root Root) holdsGamesOf(system protocol.System) bool {
	return system == root.System || system == protocol.Model3Platform && HoldsModel3(root.System)
}

func model3SetCandidate(system protocol.System, name string) *model3.Set {
	if !HoldsModel3(system) || !strings.EqualFold(path.Ext(name), ".zip") {
		return nil
	}
	return model3.LookupSet(name)
}

func classifyModel3Set(source io.ReaderAt, sourceSize int64, candidate *Candidate) {
	if _, err := zip.NewReader(source, sourceSize); err != nil {
		invalidateZIP(candidate, reasonZIPCorrupt)
	}
}

func mergedModel3Clones(source io.ReaderAt, sourceSize int64, parentName string) []*model3.Set {
	clones := model3.MergedClones(parentName)
	if len(clones) == 0 {
		return nil
	}
	zr, err := zip.NewReader(source, sourceSize)
	if err != nil {
		return nil
	}
	var out []*model3.Set
	for _, clone := range clones {
		if clone.HasAllROMs(zr) {
			out = append(out, clone)
		}
	}
	return out
}

// OpenModel3 opens a supported Model 3 MAME set zip (or merged
// <parent>.zip#<clone> selector, with optional split parent zip fallback in
// the same directory) and emits a validated, content-addressed FESM3R1 stream
// ready to stage onto DE25 LPDDR4 Bank B.
func OpenModel3(ctx context.Context, libraryRoot, relPath string) (_ *PceCDImage, resultErr error) {
	zipRel, set := SplitModel3Path(relPath)
	if set == nil {
		return nil, errors.New("unsupported Sega Model 3 ROM set")
	}
	root, err := os.OpenRoot(libraryRoot)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	dir, err := root.OpenRoot(path.Dir(zipRel))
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

	own, err := openZip(path.Base(zipRel))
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
