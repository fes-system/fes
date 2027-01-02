// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path"
	"slices"
	"strings"

	"github.com/fes-system/fes/sources/software/hostclient"
)

const (
	// BIOSFoldersConfigPath persists player-picked BIOS folders on the boot FAT volume.
	BIOSFoldersConfigPath = "FES/BIOSDIRS.JSON"
	// MaxBIOSFoldersConfigBytes bounds FES/BIOSDIRS.JSON reads and writes.
	MaxBIOSFoldersConfigBytes = 8192
)

// ErrUnknownBIOSFolder is returned when forgetting a BIOS folder that was not chosen.
var ErrUnknownBIOSFolder = errors.New("nativefabric: BIOS folder was not chosen")

// BIOSFoldersProvider connects ProgramBackend's /api/v1/library/bios/folders
// endpoints to persistent FES/BIOSDIRS.JSON storage and BIOSStore scanning.
type BIOSFoldersProvider interface {
	ListBIOSFolders(ctx context.Context, offers bool) (hostclient.BIOSFolders, error)
	ChooseBIOSFolder(ctx context.Context, folderPath string) (hostclient.BIOSFolders, error)
	ForgetBIOSFolder(ctx context.Context, folderPath string) (hostclient.BIOSFolders, error)
}

type biosFoldersDoc struct {
	Version int      `json:"version"`
	Folders []string `json:"folders"`
}

// NormalizeBIOSFolderPath validates and normalizes a card (/fesdata3/...) or
// network share (/smb0/...) BIOS folder path, returning the display path and
// the storage-relative path inside FESDATA3 (or "" for /smb0 paths).
func NormalizeBIOSFolderPath(raw string) (display string, dataRel string, ok bool) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || strings.ContainsAny(trimmed, "\\\x00") {
		return "", "", false
	}
	if smbClean, _, isSMB := cleanSMBPath(trimmed); isSMB {
		return smbClean, strings.TrimPrefix(smbClean, "/"), true
	}
	if !strings.HasPrefix(trimmed, "/") {
		trimmed = "/" + trimmed
	}
	cleaned := path.Clean(trimmed)
	if cleaned == "/" || strings.Contains(cleaned, "/..") || strings.HasPrefix(cleaned, "/..") {
		return "", "", false
	}
	prefix := "/" + FESData3MountPrefix
	if cleaned == prefix {
		return "", "", false
	}
	if !strings.HasPrefix(cleaned, prefix+"/") {
		return "", "", false
	}
	rel := strings.TrimPrefix(cleaned, prefix+"/")
	for _, seg := range strings.Split(rel, "/") {
		if seg == "" || seg == "." || seg == ".." || strings.HasPrefix(seg, ".") {
			return "", "", false
		}
	}
	return cleaned, rel, true
}

func normalizeBIOSFolders(folders []string) ([]string, error) {
	out := make([]string, 0, len(folders))
	for _, raw := range folders {
		clean, _, ok := NormalizeBIOSFolderPath(raw)
		if !ok {
			return nil, fmt.Errorf("invalid BIOS folder path %q", raw)
		}
		if !slices.Contains(out, clean) {
			out = append(out, clean)
		}
	}
	return out, nil
}

// EncodeBIOSFolders validates and JSON-encodes player-picked BIOS folders.
func EncodeBIOSFolders(folders []string) ([]byte, error) {
	norm, err := normalizeBIOSFolders(folders)
	if err != nil {
		return nil, err
	}
	raw, err := json.MarshalIndent(biosFoldersDoc{Version: 1, Folders: norm}, "", "  ")
	if err != nil {
		return nil, err
	}
	raw = append(raw, '\n')
	if len(raw) > MaxBIOSFoldersConfigBytes {
		return nil, fmt.Errorf("BIOS folders config exceeds %d bytes", MaxBIOSFoldersConfigBytes)
	}
	return raw, nil
}

// DecodeBIOSFolders parses and validates FES/BIOSDIRS.JSON bytes.
func DecodeBIOSFolders(raw []byte) ([]string, error) {
	if len(raw) > MaxBIOSFoldersConfigBytes {
		return nil, fmt.Errorf("BIOS folders config exceeds %d bytes", MaxBIOSFoldersConfigBytes)
	}
	var doc biosFoldersDoc
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&doc); err != nil {
		return nil, fmt.Errorf("invalid BIOS folders config: %w", err)
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, errors.New("trailing data in BIOS folders config")
	}
	if doc.Version != 1 {
		return nil, fmt.Errorf("unsupported BIOS folders config version %d", doc.Version)
	}
	return normalizeBIOSFolders(doc.Folders)
}

// SetBIOSFolders attaches or clears the BIOS-folders handler on ProgramBackend.
func (b *ProgramBackend) SetBIOSFolders(provider BIOSFoldersProvider) {
	if b == nil {
		return
	}
	b.viewMu.Lock()
	b.biosFolders = provider
	b.viewMu.Unlock()
}

func (b *ProgramBackend) getBIOSFolders() BIOSFoldersProvider {
	b.viewMu.RLock()
	p := b.biosFolders
	b.viewMu.RUnlock()
	return p
}

func (b *ProgramBackend) biosFoldersRequest(r *http.Request) (*http.Response, bool, error) {
	switch r.URL.Path {
	case "/api/v1/library/bios/folders":
		switch r.Method {
		case http.MethodGet:
			resp, err := b.handleListBIOSFolders(r)
			return resp, true, err
		case http.MethodPost:
			resp, err := b.handleChooseBIOSFolder(r)
			return resp, true, err
		case http.MethodDelete:
			resp, err := b.handleForgetBIOSFolder(r)
			return resp, true, err
		default:
			resp, err := programError(r, http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use GET, POST or DELETE")
			if resp != nil {
				resp.Header.Set("Allow", "GET, POST, DELETE")
			}
			return resp, true, err
		}
	case "/api/v1/library/bios/shares":
		if r.Method == http.MethodPost {
			resp, err := programError(r, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "opening extra BIOS shares is unavailable on FesOS")
			return resp, true, err
		}
	}
	return nil, false, nil
}

func (b *ProgramBackend) handleListBIOSFolders(r *http.Request) (*http.Response, error) {
	query := r.URL.Query()
	offers := query.Get("offers") == "1"
	if len(query) > 1 || (len(query) == 1 && !offers) {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "listing BIOS folders takes only offers=1")
	}
	p := b.getBIOSFolders()
	if p == nil {
		return programResponse(r, http.StatusOK, normalizeBIOSFoldersResponse(hostclient.BIOSFolders{}))
	}
	list, err := p.ListBIOSFolders(r.Context(), offers)
	if err != nil {
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}
	return programResponse(r, http.StatusOK, normalizeBIOSFoldersResponse(list))
}

func (b *ProgramBackend) handleChooseBIOSFolder(r *http.Request) (*http.Response, error) {
	p := b.getBIOSFolders()
	if p == nil {
		return programError(r, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "BIOS folders unavailable")
	}
	rawPath, errResp, err := decodePlacePathBody(r)
	if errResp != nil || err != nil {
		return errResp, err
	}
	clean, _, ok := NormalizeBIOSFolderPath(rawPath)
	if !ok {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "pick a folder on the card (/fesdata3) or /smb0")
	}
	list, chooseErr := p.ChooseBIOSFolder(r.Context(), clean)
	if chooseErr != nil {
		if errors.Is(chooseErr, ErrInvalidShareRequest) {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", chooseErr.Error())
		}
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", chooseErr.Error())
	}
	return programResponse(r, http.StatusCreated, normalizeBIOSFoldersResponse(list))
}

func (b *ProgramBackend) handleForgetBIOSFolder(r *http.Request) (*http.Response, error) {
	query := r.URL.Query()
	if len(query) != 1 || len(query["path"]) != 1 {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "give the folder's path")
	}
	clean, _, ok := NormalizeBIOSFolderPath(query.Get("path"))
	if !ok {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "invalid BIOS folder path")
	}
	p := b.getBIOSFolders()
	if p == nil {
		return programError(r, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "BIOS folders unavailable")
	}
	list, forgetErr := p.ForgetBIOSFolder(r.Context(), clean)
	if forgetErr != nil {
		if errors.Is(forgetErr, ErrUnknownBIOSFolder) {
			return programError(r, http.StatusNotFound, "NOT_FOUND", forgetErr.Error())
		}
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", forgetErr.Error())
	}
	return programResponse(r, http.StatusOK, normalizeBIOSFoldersResponse(list))
}

func normalizeBIOSFoldersResponse(list hostclient.BIOSFolders) hostclient.BIOSFolders {
	if list.Folders == nil {
		list.Folders = []hostclient.BIOSFolder{}
	}
	if list.Offers == nil {
		list.Offers = []hostclient.BIOSShareOffer{}
	}
	return list
}
