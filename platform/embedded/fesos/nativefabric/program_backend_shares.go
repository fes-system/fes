// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
)

const (
	smbMountPrefix        = "/smb0"
	maxShareRequestBytes  = 16 << 10
	maxBrowseFolders      = 200
	browseCountTimeBudget = 1500 * time.Millisecond
)

var (
	// ErrShareNotFound reports that no configured network share matches the requested ID.
	ErrShareNotFound = errors.New("nativefabric: network share not found")
	// ErrShareNotMounted reports that /smb0 is currently unmounted.
	ErrShareNotMounted = errors.New("nativefabric: network share is not mounted")
	// ErrInvalidShareRequest reports malformed share configuration or browse path input.
	ErrInvalidShareRequest = errors.New("nativefabric: invalid network share request")
)

var recognizedGameExtensions = func() map[string]bool {
	exts := make(map[string]bool)
	for _, scan := range fesData3SystemScans {
		for _, rule := range scan.rules {
			if rule.ext != "" {
				exts[strings.ToLower(rule.ext)] = true
			}
		}
	}
	return exts
}()

// NetworkShareProvider connects ProgramBackend's Tenfoot network-share and
// folder-browser endpoints to the live /smb0 SMB client.
type NetworkShareProvider interface {
	ListNetworkShares(ctx context.Context) hostclient.NetworkShares
	AddNetworkShare(ctx context.Context, server, share, username, password, domain string) (hostclient.NetworkShare, error)
	RemoveNetworkShare(ctx context.Context, id string) error
	BrowseSMBFolder(ctx context.Context, relPath string) ([]fs.DirEntry, error)
}

// SetNetworkShares attaches or clears the live /smb0 provider for Tenfoot.
func (b *ProgramBackend) SetNetworkShares(provider NetworkShareProvider) {
	if b == nil {
		return
	}
	b.viewMu.Lock()
	b.networkShares = provider
	b.viewMu.Unlock()
}

func (b *ProgramBackend) getNetworkShares() NetworkShareProvider {
	b.viewMu.RLock()
	p := b.networkShares
	b.viewMu.RUnlock()
	return p
}

func (b *ProgramBackend) networkSharesRequest(r *http.Request) (*http.Response, bool, error) {
	reqPath := r.URL.Path
	switch {
	case reqPath == "/api/v1/library/network-shares":
		switch r.Method {
		case http.MethodGet:
			resp, err := b.handleListNetworkShares(r)
			return resp, true, err
		case http.MethodPost:
			resp, err := b.handleAddNetworkShare(r)
			return resp, true, err
		}
	case strings.HasPrefix(reqPath, "/api/v1/library/network-shares/") && r.Method == http.MethodDelete:
		id := strings.TrimPrefix(reqPath, "/api/v1/library/network-shares/")
		resp, err := b.handleRemoveNetworkShare(r, id)
		return resp, true, err
	case reqPath == "/api/v1/library/browse" && r.Method == http.MethodGet:
		resp, err := b.handleBrowseGamesFolder(r)
		return resp, true, err
	}
	return nil, false, nil
}

func (b *ProgramBackend) handleListNetworkShares(r *http.Request) (*http.Response, error) {
	if len(r.URL.Query()) != 0 {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "listing network shares takes no parameters")
	}
	p := b.getNetworkShares()
	if p == nil {
		return programResponse(r, http.StatusOK, hostclient.NetworkShares{
			Supported: false,
			Shares:    []hostclient.NetworkShare{},
		})
	}
	list := p.ListNetworkShares(r.Context())
	if list.Shares == nil {
		list.Shares = []hostclient.NetworkShare{}
	}
	return programResponse(r, http.StatusOK, list)
}

type programAddNetworkShareRequest struct {
	Server   string `json:"server"`
	Share    string `json:"share"`
	Username string `json:"username"`
	Password string `json:"password"`
	Domain   string `json:"domain"`
}

func (b *ProgramBackend) handleAddNetworkShare(r *http.Request) (*http.Response, error) {
	p := b.getNetworkShares()
	if p == nil {
		return programError(r, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "network shares unavailable")
	}
	var data []byte
	var err error
	if r.Body != nil {
		data, err = io.ReadAll(io.LimitReader(r.Body, maxShareRequestBytes+1))
		if err != nil {
			return nil, err
		}
	}
	if len(data) > maxShareRequestBytes {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "request too large")
	}
	var req programAddNetworkShareRequest
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "invalid JSON request")
	}
	req.Server = strings.TrimSpace(req.Server)
	req.Share = strings.TrimSpace(req.Share)
	if req.Server == "" || strings.Trim(req.Share, `/\`) == "" {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "give a server and a share name")
	}
	added, err := p.AddNetworkShare(r.Context(), req.Server, req.Share, req.Username, req.Password, req.Domain)
	if err != nil {
		if errors.Is(err, ErrInvalidShareRequest) {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		}
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}
	return programResponse(r, http.StatusCreated, added)
}

func (b *ProgramBackend) handleRemoveNetworkShare(r *http.Request, id string) (*http.Response, error) {
	if id == "" || strings.Contains(id, "/") {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "invalid share id")
	}
	p := b.getNetworkShares()
	if p == nil {
		return programError(r, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "network shares unavailable")
	}
	if err := p.RemoveNetworkShare(r.Context(), id); err != nil {
		if errors.Is(err, ErrShareNotFound) {
			return programError(r, http.StatusNotFound, "NOT_FOUND", err.Error())
		}
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}
	return programResponse(r, http.StatusNoContent, nil)
}

func cleanSMBPath(raw string) (cleanAbs string, rel string, ok bool) {
	s := strings.TrimSpace(strings.ReplaceAll(raw, `\`, "/"))
	if s == "" || !strings.HasPrefix(s, smbMountPrefix) {
		return "", "", false
	}
	if s != smbMountPrefix && !strings.HasPrefix(s, smbMountPrefix+"/") {
		return "", "", false
	}
	for _, seg := range strings.Split(s, "/") {
		if seg == ".." {
			return "", "", false
		}
	}
	cleaned := path.Clean(s)
	if cleaned == smbMountPrefix {
		return smbMountPrefix, "", true
	}
	sub, inside := strings.CutPrefix(cleaned, smbMountPrefix+"/")
	if !inside || sub == "" || strings.Contains(sub, "..") {
		return "", "", false
	}
	return cleaned, sub, true
}

func isUsableGameFilename(name string) bool {
	if name == "" || strings.HasPrefix(name, ".") {
		return false
	}
	if strings.EqualFold(name, "README.md") {
		return false
	}
	ext := strings.ToLower(path.Ext(name))
	if ext == "" || ext == name {
		return false
	}
	return recognizedGameExtensions[ext]
}

func (b *ProgramBackend) handleBrowseGamesFolder(r *http.Request) (*http.Response, error) {
	query := r.URL.Query()
	if len(query) != 1 || len(query["path"]) != 1 {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "give one path to browse")
	}
	cleanAbs, rel, ok := cleanSMBPath(query.Get("path"))
	if !ok {
		return programError(r, http.StatusBadRequest, "BAD_REQUEST", "pick a folder on /smb0")
	}
	p := b.getNetworkShares()
	if p == nil {
		return programError(r, http.StatusNotImplemented, "UNSUPPORTED_OPERATION", "network shares unavailable")
	}
	entries, err := p.BrowseSMBFolder(r.Context(), rel)
	if err != nil {
		if errors.Is(err, ErrShareNotMounted) || errors.Is(err, fs.ErrNotExist) {
			return programError(r, http.StatusNotFound, "NOT_FOUND", err.Error())
		}
		if errors.Is(err, ErrInvalidShareRequest) {
			return programError(r, http.StatusBadRequest, "BAD_REQUEST", err.Error())
		}
		return programError(r, http.StatusBadGateway, "SOURCE_UNAVAILABLE", err.Error())
	}

	var files, usable int
	var subdirs []string
	for _, entry := range entries {
		name := entry.Name()
		if name == "" || strings.HasPrefix(name, ".") {
			continue
		}
		if entry.IsDir() {
			subdirs = append(subdirs, name)
		} else {
			files++
			if isUsableGameFilename(name) {
				usable++
			}
		}
	}
	sort.Slice(subdirs, func(i, j int) bool { return strings.ToLower(subdirs[i]) < strings.ToLower(subdirs[j]) })

	countCtx, cancel := context.WithTimeout(r.Context(), browseCountTimeBudget)
	defer cancel()
	folders := make([]hostclient.GamesFolder, 0, len(subdirs))
	for i, name := range subdirs {
		subAbs := cleanAbs + "/" + name
		subRel := name
		if rel != "" {
			subRel = rel + "/" + name
		}
		gf := hostclient.GamesFolder{
			Name: name,
			Path: subAbs,
		}
		if i >= maxBrowseFolders || countCtx.Err() != nil {
			gf.Uncounted = true
			folders = append(folders, gf)
			continue
		}
		children, childErr := p.BrowseSMBFolder(countCtx, subRel)
		if childErr != nil {
			gf.Uncounted = true
			folders = append(folders, gf)
			continue
		}
		for _, child := range children {
			cName := child.Name()
			if cName == "" || strings.HasPrefix(cName, ".") {
				continue
			}
			if child.IsDir() {
				gf.Folders++
			} else {
				gf.Files++
				if isUsableGameFilename(cName) {
					gf.Usable++
				}
			}
		}
		folders = append(folders, gf)
	}

	return programResponse(r, http.StatusOK, hostclient.GamesFolderListing{
		Path:    cleanAbs,
		Folders: folders,
		Files:   files,
		Usable:  usable,
	})
}
