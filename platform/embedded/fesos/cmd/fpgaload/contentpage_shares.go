//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net/netip"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/contentpage"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/network"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/smbclient"
	"github.com/fes-system/fes/sources/software/hostclient"
)

type dynamicSMBMount struct {
	mgr *smbclient.Manager
}

func (m dynamicSMBMount) Open(name string) (fs.File, error) {
	if m.mgr == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	fsys := m.mgr.MountedFS()
	if fsys == nil {
		return nil, &fs.PathError{Op: "open", Path: name, Err: fs.ErrNotExist}
	}
	return fsys.Open(name)
}

func (m dynamicSMBMount) ReadDir(name string) ([]fs.DirEntry, error) {
	if m.mgr == nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	fsys := m.mgr.MountedFS()
	if fsys == nil {
		return nil, &fs.PathError{Op: "readdir", Path: name, Err: fs.ErrNotExist}
	}
	return fsys.ReadDir(name)
}

type smbUDPConnAdapter struct {
	conn *network.UDPConn
}

func (a smbUDPConnAdapter) SendTo(ctx context.Context, dst netip.AddrPort, payload []byte) error {
	return a.conn.SendTo(ctx, dst, payload)
}

func (a smbUDPConnAdapter) ReadFrom(ctx context.Context) (netip.AddrPort, []byte, error) {
	pkt, err := a.conn.ReadFrom(ctx)
	if err != nil {
		return netip.AddrPort{}, nil, err
	}
	return pkt.From, pkt.Payload, nil
}

func (a smbUDPConnAdapter) Close() error {
	return a.conn.Close()
}

func subnetBroadcastForCIDR(cidr string) (netip.Addr, bool) {
	pfx, err := netip.ParsePrefix(cidr)
	if err != nil || !pfx.IsValid() || !pfx.Addr().Is4() || pfx.Bits() <= 0 || pfx.Bits() >= 31 {
		return netip.Addr{}, false
	}
	mask := uint32(0xffffffff) << uint(32-pfx.Bits())
	ip := pfx.Masked().Addr().As4()
	bcast := (uint32(ip[0])<<24 | uint32(ip[1])<<16 | uint32(ip[2])<<8 | uint32(ip[3])) | ^mask
	return netip.AddrFrom4([4]byte{byte(bcast >> 24), byte(bcast >> 16), byte(bcast >> 8), byte(bcast)}), true
}

const contentPageShareID = "smb0"

type contentPageShares struct {
	mgr     *smbclient.Manager
	service *nativefabric.ProgramService
	lease   *sdcontrol.Session
	backend *nativefabric.ProgramBackend
	store   *packagestore.Store

	placesMu sync.Mutex
	places   []string
}

func newContentPageShares(
	mgr *smbclient.Manager,
	service *nativefabric.ProgramService,
	lease *sdcontrol.Session,
	backend *nativefabric.ProgramBackend,
	store *packagestore.Store,
) *contentPageShares {
	if mgr == nil {
		return nil
	}
	return &contentPageShares{
		mgr:     mgr,
		service: service,
		lease:   lease,
		backend: backend,
		store:   store,
	}
}

func (c *contentPageShares) LoadPlaces(initial []string) {
	c.placesMu.Lock()
	c.places = append([]string(nil), initial...)
	c.placesMu.Unlock()
	if c.backend != nil {
		c.backend.SetSMBPlaces(initial)
	}
}

func (c *contentPageShares) placesSnapshot() []string {
	c.placesMu.Lock()
	out := append([]string(nil), c.places...)
	c.placesMu.Unlock()
	return out
}

func (c *contentPageShares) refreshLibrary(ctx context.Context) error {
	if c.backend == nil || c.store == nil || c.service == nil {
		return nil
	}
	return runWithShellStorage(ctx, c.service, c.lease, func(rCtx context.Context) error {
		return c.backend.RefreshFESData3Games(rCtx, c.store)
	})
}

func (c *contentPageShares) persistPlaces(ctx context.Context, places []string) error {
	if programWritableVol == nil || c.service == nil {
		return nil
	}
	if len(places) == 0 {
		return runWithShellStorage(ctx, c.service, c.lease, func(rCtx context.Context) error {
			if err := programWritableVol.RemoveFile(rCtx, nativefabric.SMBPlacesConfigPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return programWritableVol.Flush()
		})
	}
	raw, err := nativefabric.EncodeSMBPlaces(places)
	if err != nil {
		return err
	}
	return runWithShellStorage(ctx, c.service, c.lease, func(rCtx context.Context) error {
		return writeShellFATFile(rCtx, nativefabric.SMBPlacesConfigPath, raw)
	})
}

func (c *contentPageShares) ListConfiguredShares(context.Context) []contentpage.ConfiguredShare {
	st := c.mgr.Status()
	if !st.Mounted && st.Share == "" {
		return nil
	}
	server := st.Host
	if server == "" {
		server = st.Share
	}
	return []contentpage.ConfiguredShare{{
		ID:       contentPageShareID,
		Server:   server,
		Share:    st.ShareName,
		Username: st.Username,
		Mounted:  st.Mounted,
		Error:    st.LastError,
	}}
}

func (c *contentPageShares) FindShareServers(ctx context.Context) ([]contentpage.ShareServer, error) {
	found := c.mgr.DiscoverServers(ctx, 2*time.Second)
	out := make([]contentpage.ShareServer, 0, len(found))
	for _, s := range found {
		out = append(out, contentpage.ShareServer{
			Name:    s.Name,
			Address: s.Address,
			Via:     s.Via,
		})
	}
	return out, nil
}

func (c *contentPageShares) ListShareNames(ctx context.Context, req contentpage.ShareListRequest) ([]string, error) {
	listCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	return c.mgr.ListShares(listCtx, smbclient.ListSharesRequest{
		Address:  req.Address,
		Username: req.Username,
		Password: req.Password,
		Domain:   req.Domain,
	})
}

func (c *contentPageShares) AddShare(ctx context.Context, req contentpage.ShareAddRequest) (contentpage.ConfiguredShare, error) {
	server := strings.TrimLeft(strings.TrimSpace(req.Server), `\/`)
	share := strings.Trim(strings.TrimSpace(req.Share), `\/`)
	cfg, err := smbclient.ValidateConfig(smbclient.ShareConfig{
		Share:     fmt.Sprintf("smb://%s/%s", server, share),
		Username:  req.Username,
		Password:  req.Password,
		Domain:    req.Domain,
		AutoMount: true,
	})
	if err != nil {
		return contentpage.ConfiguredShare{}, err
	}
	mountCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	st, err := c.mgr.Mount(mountCtx, cfg)
	if err != nil {
		return contentpage.ConfiguredShare{}, err
	}
	if programWritableVol != nil && c.service != nil {
		raw, encErr := smbclient.EncodeConfig(cfg)
		if encErr != nil {
			_ = c.mgr.Unmount()
			return contentpage.ConfiguredShare{}, encErr
		}
		if saveErr := runWithShellStorage(ctx, c.service, c.lease, func(rCtx context.Context) error {
			return writeShellFATFile(rCtx, smbclient.ConfigPath, raw)
		}); saveErr != nil {
			_ = c.mgr.Unmount()
			return contentpage.ConfiguredShare{}, saveErr
		}
	}
	if len(c.placesSnapshot()) > 0 {
		if refErr := c.refreshLibrary(ctx); refErr != nil {
			fmt.Printf("FES_NATIVE_SMB_REFRESH_WARN op=mount err=%q\n", refErr)
		}
	}
	return contentpage.ConfiguredShare{
		ID:       contentPageShareID,
		Server:   server,
		Share:    share,
		Username: cfg.Username,
		Mounted:  st.Mounted,
		Error:    st.LastError,
	}, nil
}

func (c *contentPageShares) RemoveShare(ctx context.Context, id string) error {
	if id != contentPageShareID {
		return contentpage.ErrShareNotFound
	}
	if err := c.mgr.Unmount(); err != nil {
		return err
	}
	if programWritableVol != nil && c.service != nil {
		if err := runWithShellStorage(ctx, c.service, c.lease, func(rCtx context.Context) error {
			if err := programWritableVol.RemoveFile(rCtx, smbclient.ConfigPath); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			return programWritableVol.Flush()
		}); err != nil {
			return err
		}
	}
	if len(c.placesSnapshot()) > 0 {
		if refErr := c.refreshLibrary(ctx); refErr != nil {
			fmt.Printf("FES_NATIVE_SMB_REFRESH_WARN op=unmount err=%q\n", refErr)
		}
	}
	return nil
}

func (c *contentPageShares) ListNetworkShares(ctx context.Context) hostclient.NetworkShares {
	configured := c.ListConfiguredShares(ctx)
	out := hostclient.NetworkShares{
		Supported: true,
		Shares:    make([]hostclient.NetworkShare, 0, len(configured)),
	}
	for _, s := range configured {
		out.Shares = append(out.Shares, hostclient.NetworkShare{
			ID:       s.ID,
			Server:   s.Server,
			Share:    s.Share,
			Username: s.Username,
			Path:     "/" + contentPageShareID,
			Mounted:  s.Mounted,
			Error:    s.Error,
		})
	}
	return out
}

func (c *contentPageShares) AddNetworkShare(ctx context.Context, server, share, username, password, domain string) (hostclient.NetworkShare, error) {
	added, err := c.AddShare(ctx, contentpage.ShareAddRequest{
		Server:   server,
		Share:    share,
		Username: username,
		Password: password,
		Domain:   domain,
	})
	if err != nil {
		if errors.Is(err, smbclient.ErrInvalidConfig) {
			return hostclient.NetworkShare{}, fmt.Errorf("%w: %v", nativefabric.ErrInvalidShareRequest, err)
		}
		return hostclient.NetworkShare{}, err
	}
	return hostclient.NetworkShare{
		ID:       added.ID,
		Server:   added.Server,
		Share:    added.Share,
		Username: added.Username,
		Path:     "/" + contentPageShareID,
		Mounted:  added.Mounted,
		Error:    added.Error,
	}, nil
}

func (c *contentPageShares) RemoveNetworkShare(ctx context.Context, id string) error {
	if err := c.RemoveShare(ctx, id); err != nil {
		if errors.Is(err, contentpage.ErrShareNotFound) {
			return nativefabric.ErrShareNotFound
		}
		return err
	}
	return nil
}

func (c *contentPageShares) BrowseSMBFolder(ctx context.Context, relPath string) ([]fs.DirEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	fsys := c.mgr.MountedFS()
	if fsys == nil {
		return nil, nativefabric.ErrShareNotMounted
	}
	if ctxReader, ok := fsys.(interface {
		ReadDirContext(context.Context, string) ([]fs.DirEntry, error)
	}); ok {
		return ctxReader.ReadDirContext(ctx, relPath)
	}
	return fsys.ReadDir(relPath)
}

func (c *contentPageShares) ListGamesPlaces(context.Context) (hostclient.GamesPlaces, error) {
	places := []hostclient.GamesPlace{nativefabric.DefaultCardGamesPlace()}
	stateByPath := map[string]hostclient.GamesPlace{}
	if c.backend != nil {
		for _, st := range c.backend.SMBPlaceStates() {
			stateByPath[st.Path] = st
		}
	}
	for _, p := range c.placesSnapshot() {
		if st, ok := stateByPath[p]; ok {
			places = append(places, st)
		} else {
			places = append(places, hostclient.GamesPlace{
				Path:    p,
				State:   "waiting",
				Systems: []hostclient.GamesPlaceSystem{},
				Left:    []hostclient.GamesPlaceLeft{},
				NoCore:  []hostclient.GamesPlaceNoCore{},
			})
		}
	}
	return hostclient.GamesPlaces{
		Places: places,
		Offers: []string{},
		Chosen: []string{},
	}, nil
}

func (c *contentPageShares) AddGamesPlace(ctx context.Context, path string) (hostclient.GamesPlaces, error) {
	c.placesMu.Lock()
	prev := append([]string(nil), c.places...)
	next := append([]string(nil), c.places...)
	if !slices.Contains(next, path) {
		next = append(next, path)
	}
	if len(next) > nativefabric.MaxSMBPlaces {
		c.placesMu.Unlock()
		return hostclient.GamesPlaces{}, fmt.Errorf("%w: too many games places (max %d)", nativefabric.ErrInvalidShareRequest, nativefabric.MaxSMBPlaces)
	}
	c.places = next
	c.placesMu.Unlock()

	if err := c.persistPlaces(ctx, next); err != nil {
		c.placesMu.Lock()
		c.places = prev
		c.placesMu.Unlock()
		return hostclient.GamesPlaces{}, err
	}
	if c.backend != nil {
		c.backend.SetSMBPlaces(next)
	}
	if err := c.refreshLibrary(ctx); err != nil {
		return hostclient.GamesPlaces{}, err
	}
	return c.ListGamesPlaces(ctx)
}

func (c *contentPageShares) RemoveGamesPlace(ctx context.Context, path string) error {
	c.placesMu.Lock()
	prev := append([]string(nil), c.places...)
	idx := slices.Index(c.places, path)
	if idx < 0 {
		c.placesMu.Unlock()
		return nativefabric.ErrGamesPlaceNotFound
	}
	next := make([]string, 0, len(c.places)-1)
	next = append(next, c.places[:idx]...)
	next = append(next, c.places[idx+1:]...)
	c.places = next
	c.placesMu.Unlock()

	if err := c.persistPlaces(ctx, next); err != nil {
		c.placesMu.Lock()
		c.places = prev
		c.placesMu.Unlock()
		return err
	}
	if c.backend != nil {
		c.backend.SetSMBPlaces(next)
	}
	return c.refreshLibrary(ctx)
}

func (c *contentPageShares) ScanGamesPlace(ctx context.Context, path string) (hostclient.GamesPlaces, error) {
	if path != "/"+nativefabric.FESData3GamesRoot {
		if !slices.Contains(c.placesSnapshot(), path) {
			return hostclient.GamesPlaces{}, nativefabric.ErrGamesPlaceNotFound
		}
	}
	if err := c.refreshLibrary(ctx); err != nil {
		return hostclient.GamesPlaces{}, err
	}
	return c.ListGamesPlaces(ctx)
}
