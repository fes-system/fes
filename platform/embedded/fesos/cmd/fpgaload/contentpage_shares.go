//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/contentpage"
	"github.com/fes-system/fes/platform/embedded/fesos/nativefabric"
	"github.com/fes-system/fes/platform/embedded/fesos/sdcontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/smbclient"
)

const contentPageShareID = "smb0"

type contentPageShares struct {
	mgr     *smbclient.Manager
	service *nativefabric.ProgramService
	lease   *sdcontrol.Session
}

func newContentPageShares(mgr *smbclient.Manager, service *nativefabric.ProgramService, lease *sdcontrol.Session) contentpage.SharesProvider {
	if mgr == nil {
		return nil
	}
	return &contentPageShares{mgr: mgr, service: service, lease: lease}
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

func (c *contentPageShares) FindShareServers(context.Context) ([]contentpage.ShareServer, error) {
	return []contentpage.ShareServer{}, nil
}

func (c *contentPageShares) ListShareNames(context.Context, contentpage.ShareListRequest) ([]string, error) {
	return nil, contentpage.ErrShareListUnsupported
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
	return nil
}
