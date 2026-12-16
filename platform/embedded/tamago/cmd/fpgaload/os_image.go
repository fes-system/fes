//go:build tamago && arm64 && de25nano && de25tenfootserial

// SPDX-License-Identifier: GPL-3.0-or-later

package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"time"

	// The kit carries no CA roots; these let it verify the catalog's HTTPS.
	_ "golang.org/x/crypto/x509roots/fallback"

	"github.com/fes-system/fes/platform/embedded/tamago/board/de25nano"
	"github.com/fes-system/fes/platform/embedded/tamago/bootconfig"
	"github.com/fes-system/fes/platform/embedded/tamago/network"
	"github.com/fes-system/fes/platform/embedded/tamago/osimage"
	"github.com/fes-system/fes/platform/embedded/tamago/storagepolicy"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

// osImageFailedPath records the FIT this kit last fell back from, so the
// follower does not install it again on its own after a later boot.
const osImageFailedPath = "FES/OSFAILED.TXT"

// startOSImageFollower keeps the kit on its channel's dual-boot FIT. It runs
// after the startup trial is finalized, so the running FIT is known.
func startOSImageFollower(app *tenfoot.App, iface *network.Interface, boot *programBootSwitcher, reboot func()) {
	if app == nil || iface == nil || boot == nil || boot.vol == nil || reboot == nil {
		return
	}
	kit := &programOSImageKit{boot: boot, reboot: reboot}
	kit.recordStartupFallback(context.Background())
	follower := &osimage.Follower{
		Kit:     kit,
		Catalog: &programOSImageCatalog{iface: iface},
		Channel: app.UpdateChannel,
		Idle:    app.IdleFor,
		Log: func(format string, args ...any) {
			fmt.Printf("FES_NATIVE_OS_IMAGE "+format+"\n", args...)
		},
	}
	app.SetOSImageService(follower)
	go followOSImage(context.Background(), follower)
}

// followOSImage checks the channel FirstCheck after boot, then whenever the
// follower asks, replanning from the channel at most every Interval.
func followOSImage(ctx context.Context, f *osimage.Follower) {
	timer := time.NewTimer(osimage.FirstCheck)
	defer timer.Stop()
	var refreshed time.Time
	for {
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
		}
		refresh := refreshed.IsZero() || time.Since(refreshed) >= osimage.Interval
		if refresh {
			refreshed = time.Now()
		}
		timer.Reset(f.CheckOnce(ctx, refresh))
	}
}

type programOSImageKit struct {
	boot   *programBootSwitcher
	reboot func()
}

func (k *programOSImageKit) Running(ctx context.Context) (string, error) {
	var sum [32]byte
	err := k.boot.runWithStorage(ctx, func(context.Context) error {
		var err error
		sum, err = k.boot.vol.DualBootUploadSHA256()
		return err
	})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%x", sum), nil
}

func (k *programOSImageKit) Failed(ctx context.Context) (string, error) {
	var raw []byte
	err := k.boot.runWithStorage(ctx, func(context.Context) error {
		var err error
		raw, err = fs.ReadFile(k.boot.vol, osImageFailedPath)
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(raw)), "failed="))
	if len(sha) != 64 {
		return "", fmt.Errorf("%s is malformed", osImageFailedPath)
	}
	return sha, nil
}

// recordStartupFallback remembers a FIT whose trial this boot rolled back.
func (k *programOSImageKit) recordStartupFallback(ctx context.Context) {
	status, err := k.boot.BootOSStatus(ctx)
	if err != nil || status.Trial == nil || status.Trial.State != bootconfig.TrialStateRolledBack || len(status.Trial.SHA256) != 64 {
		return
	}
	raw := []byte("failed=" + status.Trial.SHA256 + "\n")
	err = k.boot.runWithStorage(ctx, func(actionCtx context.Context) error {
		if _, err := fs.Stat(k.boot.vol, osImageFailedPath); err == nil {
			if err := k.boot.vol.ReplaceFile(actionCtx, osImageFailedPath, raw); err != nil {
				return err
			}
		} else if err := k.boot.vol.CreateFile(actionCtx, osImageFailedPath, raw); err != nil {
			return err
		}
		return k.boot.vol.Flush()
	})
	fmt.Printf("FES_NATIVE_OS_IMAGE fell back from %s recorded=%t\n", status.Trial.SHA256, err == nil)
}

func (k *programOSImageKit) Install(ctx context.Context, fit []byte) error {
	if err := storagepolicy.ValidateDualBootFIT(fit); err != nil {
		return err
	}
	if _, err := k.boot.UploadBootImage(ctx, fit, true); err != nil {
		return err
	}
	k.reboot()
	return nil
}

// programOSImageCatalog reads the official catalog over the kit's network.
type programOSImageCatalog struct {
	iface *network.Interface
}

func (c *programOSImageCatalog) remote() (*corecatalog.RemoteClient, error) {
	resolver, err := network.NewDNSResolverFunc(func(ctx context.Context, name string) (network.DNSAnswer, error) {
		addrs, err := c.iface.ResolveA(ctx, name, network.DNSConfig{})
		return network.DNSAnswer{Addrs: addrs, TTL: time.Minute}, err
	}, nil)
	if err != nil {
		return nil, err
	}
	client, err := c.iface.NewHTTPClient(network.TransportConfig{
		TLSConfig:     &tls.Config{},
		Resolver:      resolver,
		WallClock:     func() time.Time { t, _ := de25nano.WallTime(); return t },
		ClientTimeout: 30 * time.Second,
	})
	if err != nil {
		return nil, err
	}
	return &corecatalog.RemoteClient{HTTPClient: client}, nil
}

func (c *programOSImageCatalog) Index(ctx context.Context, channel string) (corecatalog.Source, corecatalog.IndexV2, error) {
	if _, ok := de25nano.WallTime(); !ok {
		return corecatalog.Source{}, corecatalog.IndexV2{}, errors.New("wall clock not synchronized yet")
	}
	remote, err := c.remote()
	if err != nil {
		return corecatalog.Source{}, corecatalog.IndexV2{}, err
	}
	src := corecatalog.DefaultOfficialSource(channel)
	idx, _, err := remote.FetchIndex(ctx, src)
	return src, idx, err
}

func (c *programOSImageCatalog) Descriptor(ctx context.Context, src corecatalog.Source, entry corecatalog.OSImageV2) (corecatalog.OSImageDescriptor, error) {
	remote, err := c.remote()
	if err != nil {
		return corecatalog.OSImageDescriptor{}, err
	}
	return remote.FetchOSImageDescriptor(ctx, src, entry)
}

func (c *programOSImageCatalog) Payload(ctx context.Context, src corecatalog.Source, d corecatalog.OSImageDescriptor) ([]byte, error) {
	remote, err := c.remote()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	fit, err := remote.FetchOSImagePayload(ctx, src, d, corecatalog.MaxDualBootFITSize)
	if err == nil {
		err = storagepolicy.ValidateDualBootFIT(fit)
	}
	return fit, err
}
