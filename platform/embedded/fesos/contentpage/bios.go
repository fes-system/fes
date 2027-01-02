// SPDX-License-Identifier: GPL-3.0-or-later

package contentpage

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"path"
	"slices"
	"strings"
	"sync"

	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/sources/software/contentpage"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/romfiles"
	"github.com/fes-system/fes/sources/software/systems"
)

// BIOSProvider supplies installed core descriptors, read-only access to the
// FESDATA3 filesystem for BIOS scanning, and a callback fired after BIOS uploads.
type BIOSProvider interface {
	InstalledDescriptors(ctx context.Context) ([]corepackage.Descriptor, error)
	WithDataFS(ctx context.Context, fn func(fsys fs.FS) error) error
	OnBIOSUpdated(ctx context.Context)
}

// BIOSStore shares card access and the publish lock between local Tenfoot
// and the optional content page. The latter also publishes game files.
type BIOSStore struct {
	storage    Storage
	bios       BIOSProvider
	publishMu  sync.Mutex
	extraMu    sync.RWMutex
	extraRoots []string
}

// SetExtraBIOSRoots registers additional data-partition-relative folders (for
// example player-picked BIOS folders on the card or /smb0) scanned alongside
// the default BIOS and games/BIOS roots.
func (s *BIOSStore) SetExtraBIOSRoots(roots []string) {
	if s == nil {
		return
	}
	cleaned := make([]string, 0, len(roots))
	for _, raw := range roots {
		r := path.Clean(strings.TrimPrefix(strings.TrimSpace(raw), "/"))
		if !fs.ValidPath(r) || r == "." || slices.Contains(cleaned, r) {
			continue
		}
		cleaned = append(cleaned, r)
	}
	s.extraMu.Lock()
	s.extraRoots = cleaned
	s.extraMu.Unlock()
}

func (s *BIOSStore) biosRoots() []string {
	roots := []string{"BIOS", "games/BIOS"}
	s.extraMu.RLock()
	extra := append([]string(nil), s.extraRoots...)
	s.extraMu.RUnlock()
	for _, r := range extra {
		if !slices.Contains(roots, r) {
			roots = append(roots, r)
		}
	}
	return roots
}

// NewBIOSStore creates a card store without starting any network services.
func NewBIOSStore(storage Storage, bios BIOSProvider) *BIOSStore {
	return &BIOSStore{storage: storage, bios: bios}
}

func (s *BIOSStore) biosNeeds(ctx context.Context) ([]contentpage.BIOSNeed, error) {
	if s.bios == nil {
		return nil, nil
	}
	descriptors, err := s.bios.InstalledDescriptors(ctx)
	if err != nil {
		return nil, err
	}
	offered := make(map[protocol.System]bool)
	for _, spec := range nativefabric.FESData3Systems() {
		offered[protocol.System(spec.ID)] = true
	}
	for _, d := range descriptors {
		if d.Core.System != "" {
			offered[protocol.System(d.Core.System)] = true
		}
		if spec, ok := protocol.SystemBIOSForCore(d.Core.ID); ok {
			offered[spec.System] = true
		}
	}
	return contentpage.ComputeBIOSNeeds(descriptors, offered, nil), nil
}

func (s *BIOSStore) biosState(ctx context.Context) ([]contentpage.BIOSItem, error) {
	if s.bios == nil {
		return nil, nil
	}
	needs, err := s.biosNeeds(ctx)
	if err != nil || len(needs) == 0 {
		return []contentpage.BIOSItem{}, err
	}
	return s.biosItems(ctx, needs)
}

func (s *BIOSStore) biosItems(ctx context.Context, needs []contentpage.BIOSNeed) ([]contentpage.BIOSItem, error) {
	out := make([]contentpage.BIOSItem, 0, len(needs))
	err := s.bios.WithDataFS(ctx, func(fsys fs.FS) error {
		shared := make(map[protocol.System][]string)
		extraRoots := s.biosRoots()[2:]
		for _, root := range s.biosRoots() {
			classified, err := systems.SortBIOSFolderFS(fsys, root)
			if err != nil {
				continue
			}
			for sys, dirs := range classified {
				for _, d := range dirs {
					if !slices.Contains(shared[sys], d) {
						shared[sys] = append(shared[sys], d)
					}
				}
			}
		}
		// Player-picked folders may also place BIOS files directly at the top level.
		for _, root := range extraRoots {
			if info, statErr := fs.Stat(fsys, root); statErr != nil || !info.IsDir() {
				continue
			}
			for _, need := range needs {
				if !slices.Contains(shared[need.System], root) {
					shared[need.System] = append(shared[need.System], root)
				}
			}
		}
		for _, need := range needs {
			item := contentpage.BIOSItem{
				CoreID: need.CoreID,
				Core:   need.Core,
				System: need.System,
				ROMID:  need.ROMID,
				Sizes:  need.Sizes,
				Files:  []string{},
			}
			if part := need.Part; part != nil {
				item.Auto, item.Label, item.Names, item.Optional, item.Hint = true, part.Label, part.Names, part.Optional, need.Hint
			}
			fesDir, relDir, ok := nativefabric.FESData3BIOSDir(need.System)
			if ok {
				item.Folder = fesDir
				if need.Part != nil {
					if found := contentpage.FindSystemBIOSPartFS(fsys, relDir, *need.Part); found != "" {
						item.Files = append(item.Files, path.Base(found))
					}
				} else {
					for _, file := range romfiles.FindFS(ctx, fsys, relDir, need.Sizes) {
						item.Files = append(item.Files, path.Base(file.Path))
					}
				}
			}
			if len(item.Files) == 0 {
				for _, dir := range shared[need.System] {
					if need.Part != nil {
						if found := contentpage.FindSystemBIOSPartFS(fsys, dir, *need.Part); found != "" {
							item.Files = append(item.Files, path.Base(found))
							break
						}
					} else {
						for _, file := range romfiles.FindFS(ctx, fsys, dir, need.Sizes) {
							if name := path.Base(file.Path); !slices.Contains(item.Files, name) {
								item.Files = append(item.Files, name)
							}
						}
					}
				}
			}
			if len(item.Files) == 0 && need.System == protocol.DreamcastPlatform && need.Part != nil {
				if found := contentpage.FindSystemBIOSPartFS(fsys, "firmware/dc", *need.Part); found != "" {
					item.Files = append(item.Files, path.Base(found))
				}
			}
			out = append(out, item)
		}
		return nil
	})
	return out, err
}

func (s *BIOSStore) uploadBIOS(w http.ResponseWriter, r *http.Request) {
	if s.bios == nil {
		writeError(w, http.StatusNotFound, "NOT_FOUND", "BIOS uploads are not configured")
		return
	}
	if r.ContentLength <= 0 {
		writeError(w, http.StatusLengthRequired, "LENGTH_REQUIRED", "upload needs its length")
		return
	}
	query := r.URL.Query()
	needs, err := s.biosNeeds(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not inspect installed cores")
		return
	}
	need, ok := contentpage.FindBIOSNeed(needs, query.Get("core"), query.Get("rom"))
	if !ok {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "that system no longer takes this BIOS; reload")
		return
	}
	name := query.Get("name")
	if !contentpage.ValidateBIOSFilename(name) {
		writeError(w, http.StatusBadRequest, "BAD_NAME", "this file name can't be used")
		return
	}
	fesDir, relBIOSDir, ok := nativefabric.FESData3BIOSDir(need.System)
	if !ok {
		writeError(w, http.StatusBadRequest, "BAD_REQUEST", "invalid BIOS system")
		return
	}
	if need.Part != nil {
		files, bioErr := contentpage.PrepareSystemBIOSUpload(*need, needs, name, http.MaxBytesReader(w, r.Body, r.ContentLength), r.ContentLength)
		if bioErr != nil {
			writeError(w, bioErr.Status, bioErr.Code, bioErr.Message)
			return
		}
		names, problem := s.saveBIOSParts(r.Context(), relBIOSDir, files)
		if problem != nil {
			writeError(w, problem.Status, problem.Code, problem.Message)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"name": strings.Join(names, ", "), "names": names, "folder": fesDir, "auto": true})
		return
	}

	if bioErr := contentpage.ValidateFirmwareUploadSize(*need, name, r.ContentLength); bioErr != nil {
		writeError(w, bioErr.Status, bioErr.Code, bioErr.Message)
		return
	}
	if r.ContentLength > contentpage.SystemBIOSMaxBytes {
		writeError(w, http.StatusRequestEntityTooLarge, "TOO_LARGE", "this file is too big to be a BIOS")
		return
	}
	if st, err := s.storage.StorageStatus(r.Context()); err == nil && st.DiskTotalBytes > 0 {
		if r.ContentLength > st.DiskFreeBytes-contentpage.ReserveBytes {
			writeError(w, http.StatusInsufficientStorage, "NO_SPACE", "the card does not have room for this file")
			return
		}
	}
	if err := s.storage.MkdirAll(r.Context(), relBIOSDir); err != nil {
		writeError(w, http.StatusInternalServerError, "INTERNAL", "could not make the BIOS folder")
		return
	}
	replace := query.Get("replace") == "1"
	var body io.Reader = http.MaxBytesReader(w, r.Body, r.ContentLength)
	if romfiles.IsZIP(name) {
		raw := make([]byte, r.ContentLength)
		if _, err := io.ReadFull(body, raw); err != nil {
			writeError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "the upload did not finish; nothing was changed")
			return
		}
		if _, err := romfiles.FromZIP(bytes.NewReader(raw), r.ContentLength, need.Sizes); err != nil {
			writeError(w, http.StatusBadRequest, "WRONG_SIZE", fmt.Sprintf("this ZIP holds no single file of %s for %s", contentpage.FormatSizes(need.Sizes), need.Core))
			return
		}
		body = bytes.NewReader(raw)
	}
	err = s.writeBIOSFile(r.Context(), relBIOSDir, name, body, r.ContentLength, replace)
	switch {
	case errors.Is(err, fs.ErrExist):
		writeError(w, http.StatusConflict, "EXISTS", "a file with this name is already in the BIOS folder")
	case err != nil:
		writeError(w, http.StatusInternalServerError, "UPLOAD_FAILED", "the upload did not finish; nothing was changed")
	default:
		s.bios.OnBIOSUpdated(r.Context())
		writeJSON(w, http.StatusOK, map[string]any{"name": name, "folder": fesDir})
	}
}

// saveBIOSParts stages and publishes the contents of a single system pick.
// Refresh even after a partial write so a retry sees the files already saved.
func (s *BIOSStore) saveBIOSParts(ctx context.Context, dir string, files []contentpage.BIOSFile) ([]string, *contentpage.BIOSError) {
	var total int64
	for _, f := range files {
		total += int64(len(f.Data))
	}
	if st, err := s.storage.StorageStatus(ctx); err == nil && st.DiskTotalBytes > 0 && total > st.DiskFreeBytes-contentpage.ReserveBytes {
		return nil, &contentpage.BIOSError{Status: http.StatusInsufficientStorage, Code: "NO_SPACE", Message: "the card does not have room for this file"}
	}
	if err := s.storage.MkdirAll(ctx, dir); err != nil {
		return nil, &contentpage.BIOSError{Status: http.StatusInternalServerError, Code: "INTERNAL", Message: "could not make the BIOS folder"}
	}
	names := make([]string, 0, len(files))
	defer func() {
		if len(names) > 0 {
			s.bios.OnBIOSUpdated(ctx)
		}
	}()
	for _, f := range files {
		if err := s.writeBIOSFile(ctx, dir, f.Name, bytes.NewReader(f.Data), int64(len(f.Data)), true); err != nil {
			return nil, &contentpage.BIOSError{Status: http.StatusInternalServerError, Code: "UPLOAD_FAILED", Message: "could not save the BIOS file on the card"}
		}
		names = append(names, f.Name)
	}
	return names, nil
}

func (s *BIOSStore) writeBIOSFile(ctx context.Context, relDir, name string, r io.Reader, size int64, replace bool) error {
	var nonce [8]byte
	_, _ = rand.Read(nonce[:])
	partRel := path.Join(relDir, ".fes-upload-"+hex.EncodeToString(nonce[:])+".part")
	targetRel := path.Join(relDir, name)
	cleanPart := true
	defer func() {
		if cleanPart {
			_ = s.storage.RemoveFile(context.Background(), partRel)
		}
	}()
	buf := make([]byte, uploadChunkSize)
	var offset int64
	for {
		n, readErr := readFullOrEOF(r, buf)
		if n > 0 {
			if err := s.storage.AppendPart(ctx, partRel, offset, buf[:n]); err != nil {
				return err
			}
			offset += int64(n)
		}
		if errors.Is(readErr, io.EOF) {
			break
		}
		if readErr != nil {
			return readErr
		}
	}
	if offset != size {
		return errors.New("short upload")
	}
	s.publishMu.Lock()
	err := s.storage.PublishPart(ctx, partRel, targetRel, replace)
	s.publishMu.Unlock()
	if err != nil {
		return err
	}
	cleanPart = false
	return nil
}
