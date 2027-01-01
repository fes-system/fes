// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"strings"

	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/hostclient"
)

// BIOSFiles gives Tenfoot the same inventory as the games page. This reads
// the volume locally even when no network endpoint has been started.
func (s *BIOSStore) BIOSFiles(ctx context.Context) (hostclient.BIOSFiles, error) {
	var list hostclient.BIOSFiles
	items, err := s.biosState(ctx)
	if err != nil {
		return list, err
	}
	for _, i := range items {
		list.Files = append(list.Files, hostclient.BIOSFile{
			CoreID: i.CoreID, Core: i.Core, System: i.System, ROMID: i.ROMID,
			Label: i.Label, Sizes: i.Sizes, Files: i.Files, Names: i.Names, Optional: i.Optional, Auto: i.Auto,
		})
	}
	return list, nil
}

// The picker uses paths relative to the data partition. Expose only folders
// for user media. System files and staged uploads stay out of the picker.
func biosMediaPath(p string) bool {
	if !fs.ValidPath(p) || strings.ContainsAny(p, "\\\x00") {
		return false
	}
	root, _, _ := strings.Cut(p, "/")
	if root != "games" && root != "BIOS" && root != "firmware" {
		return false
	}
	for _, part := range strings.Split(p, "/") {
		if strings.HasPrefix(part, ".") {
			return false
		}
	}
	return true
}

// BIOSDirectory snapshots file metadata while the SD lease is held. Returned
// entries cannot access the volume after WithDataFS releases it.
func (s *BIOSStore) BIOSDirectory(ctx context.Context, dir string) ([]fs.DirEntry, error) {
	if s.bios == nil || (dir != "." && !biosMediaPath(dir)) {
		return nil, fs.ErrInvalid
	}
	var entries []fs.DirEntry
	err := s.bios.WithDataFS(ctx, func(vol fs.FS) error {
		children, err := fs.ReadDir(vol, dir)
		if err != nil {
			return err
		}
		for _, child := range children {
			if !biosMediaPath(path.Join(dir, child.Name())) || child.Type()&fs.ModeSymlink != 0 || (dir == "." && !child.IsDir()) {
				continue
			}
			info, err := child.Info()
			if err != nil {
				return err
			}
			if info.IsDir() || info.Mode().IsRegular() {
				entries = append(entries, fs.FileInfoToDirEntry(info))
			}
		}
		return nil
	})
	return entries, err
}

// AddBIOSFromCard reads one file, drops the read lease and only then
// publishes the validated parts through the same staging path as the LAN UI.
func (s *BIOSStore) AddBIOSFromCard(ctx context.Context, cores []string, src string) ([]string, error) {
	if !biosMediaPath(src) || path.Dir(src) == "." {
		return nil, fs.ErrInvalid
	}
	all, err := s.biosNeeds(ctx)
	if err != nil {
		return nil, err
	}
	needs := contentpage.BIOSPickerNeeds(all, cores)
	if len(needs) == 0 {
		return nil, errors.New("no installed system here takes a BIOS file")
	}
	sys := needs[0].System
	for _, n := range needs {
		if n.Part == nil || n.System != sys {
			return nil, errors.New("choose one installed system for this BIOS")
		}
	}
	_, dir, ok := nativefabric.FESData3BIOSDir(sys)
	if !ok {
		return nil, errors.New("this system has no BIOS folder")
	}
	var data []byte
	name := path.Base(src)
	err = s.bios.WithDataFS(ctx, func(vol fs.FS) error {
		f, err := vol.Open(src)
		if err != nil {
			return err
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return fs.ErrInvalid
		}
		var issue *contentpage.BIOSError
		data, issue = contentpage.ReadBIOSPick(name, info.Size(), f, needs)
		if issue != nil {
			return issue
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	items, err := s.biosItems(ctx, needs)
	if err != nil {
		return nil, err
	}
	picks, err := contentpage.MatchBIOSPick(name, data, needs, items)
	if err != nil {
		return nil, err
	}
	files := make([]contentpage.BIOSFile, 0, len(picks))
	for _, pick := range picks {
		if !contentpage.ValidateBIOSFilename(pick.Name) {
			return nil, fmt.Errorf("cannot save the file %q", pick.Name)
		}
		files = append(files, contentpage.BIOSFile{Name: pick.Name, Data: pick.Data})
	}
	names, issue := s.saveBIOSParts(ctx, dir, files)
	if issue != nil {
		return nil, issue
	}
	return names, nil
}
