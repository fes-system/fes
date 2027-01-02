// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"io/fs"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/smp"
	"github.com/fes-system/fes/sources/software/appcore"
	"github.com/fes-system/fes/sources/software/corepackage"
	dc "github.com/fes-system/fes/sources/software/dreamcast"
)

const (
	// Shared buffer offset floor matching fes_appcore.h:
	//   [0x000..0x400) fes_media_ring_t
	//   [0x400..0x410) fes_presenter_touch_rect_t
	appCoreMediaBufMinOffset = 0x410

	// Logical MediaRing unit IDs serviced by Core 0 for custom appcores.
	appCoreMediaUnitLive  uint32 = 0 // Raw media from live-media / launch tape
	appCoreMediaUnitBIOS  uint32 = 1 // fesdata3/firmware/dc/dc_boot.bin
	appCoreMediaUnitFlash uint32 = 2 // fesdata3/firmware/dc/dc_flash.bin

	// POSIX-style negative errno codes returned in MediaResp.Status.
	appCoreErrnoNoEnt  int32 = -2
	appCoreErrnoNoDev  int32 = -19
	appCoreErrnoInval  int32 = -22
	appCoreErrnoIO     int32 = -5
	appCoreMediaPollNS       = 500 * time.Microsecond
)

type appCoreMediaState struct {
	mu          sync.Mutex
	unit0Data   []byte
	biosLoaded  bool
	biosData    []byte
	biosErr     error
	flashLoaded bool
	flashData   []byte
	flashErr    error
}

func (p *programService) hasAppCoreMediaSession() bool {
	if p == nil {
		return false
	}
	p.cpuHdmi.mu.Lock()
	active := p.cpuHdmi.slotSess != nil && p.cpuHdmi.mediaStopCh != nil
	p.cpuHdmi.mu.Unlock()
	return active
}

func (p *programService) setAppCoreUnit0Media(data []byte) {
	var cp []byte
	if len(data) > 0 {
		cp = make([]byte, len(data))
		copy(cp, data)
	}
	p.appCoreMedia.mu.Lock()
	p.appCoreMedia.unit0Data = cp
	p.appCoreMedia.mu.Unlock()
}

func (p *programService) clearAppCoreMedia() {
	p.appCoreMedia.mu.Lock()
	p.appCoreMedia.unit0Data = nil
	p.appCoreMedia.biosLoaded = false
	p.appCoreMedia.biosData = nil
	p.appCoreMedia.biosErr = nil
	p.appCoreMedia.flashLoaded = false
	p.appCoreMedia.flashData = nil
	p.appCoreMedia.flashErr = nil
	p.appCoreMedia.mu.Unlock()
}

func (p *programService) startAppCoreMediaPollerLocked(sess *smp.SlotSession, desc corepackage.Descriptor) {
	if p == nil || sess == nil || desc.CPU == nil {
		return
	}
	if p.cpuHdmi.mediaStopCh != nil {
		return
	}
	stopCh := make(chan struct{})
	doneCh := make(chan struct{})
	p.cpuHdmi.mediaStopCh = stopCh
	p.cpuHdmi.mediaDoneCh = doneCh
	go func() {
		defer close(doneCh)
		ticker := time.NewTicker(appCoreMediaPollNS)
		defer ticker.Stop()
		for {
			sess.PollMediaRing(p.handleAppCoreMediaReq)
			select {
			case <-stopCh:
				return
			case <-ticker.C:
			}
		}
	}()
}

func stopAppCoreMediaPoller(stopCh, doneCh chan struct{}) {
	if stopCh == nil {
		return
	}
	close(stopCh)
	if doneCh != nil {
		<-doneCh
	}
}

func (p *programService) takeAppCoreMediaPollerLocked() (stopCh, doneCh chan struct{}) {
	stopCh = p.cpuHdmi.mediaStopCh
	doneCh = p.cpuHdmi.mediaDoneCh
	p.cpuHdmi.mediaStopCh = nil
	p.cpuHdmi.mediaDoneCh = nil
	return stopCh, doneCh
}

func (p *programService) loadAppCoreFirmwareLocked(unit uint32) ([]byte, int32) {
	var (
		loaded  *bool
		cached  *[]byte
		lastErr *error
		path    string
		maxSize int64
	)
	switch unit {
	case appCoreMediaUnitBIOS:
		loaded = &p.appCoreMedia.biosLoaded
		cached = &p.appCoreMedia.biosData
		lastErr = &p.appCoreMedia.biosErr
		path = dreamcastBIOSPath
		maxSize = dc.BIOSSize
	case appCoreMediaUnitFlash:
		loaded = &p.appCoreMedia.flashLoaded
		cached = &p.appCoreMedia.flashData
		lastErr = &p.appCoreMedia.flashErr
		path = dreamcastFlashPath
		maxSize = dc.FlashSize
	default:
		return nil, appCoreErrnoInval
	}
	if !*loaded {
		*loaded = true
		if p.store == nil {
			*lastErr = fs.ErrNotExist
		} else {
			data, err := p.store.ReadDataFile(context.Background(), path, maxSize)
			if err != nil {
				*lastErr = err
			} else {
				*cached = data
			}
		}
	}
	if *lastErr != nil {
		if errors.Is(*lastErr, fs.ErrNotExist) {
			return nil, appCoreErrnoNoEnt
		}
		return nil, appCoreErrnoIO
	}
	return *cached, 0
}

func (p *programService) handleAppCoreMediaReq(req appcore.MediaReq, shared []byte) (int32, uint32) {
	off := uint64(req.SharedBufOffset)
	length := uint64(req.Len)
	if off < appCoreMediaBufMinOffset || off > uint64(len(shared)) || length > uint64(len(shared))-off {
		return appCoreErrnoInval, 0
	}
	switch req.Op {
	case appcore.MediaOpFlush:
		return 0, 0
	case appcore.MediaOpRead:
	default:
		return appCoreErrnoInval, 0
	}

	p.appCoreMedia.mu.Lock()
	defer p.appCoreMedia.mu.Unlock()

	var data []byte
	switch req.Unit {
	case appCoreMediaUnitLive:
		if len(p.appCoreMedia.unit0Data) == 0 {
			return appCoreErrnoNoDev, 0
		}
		data = p.appCoreMedia.unit0Data
	case appCoreMediaUnitBIOS, appCoreMediaUnitFlash:
		var errno int32
		data, errno = p.loadAppCoreFirmwareLocked(req.Unit)
		if errno != 0 {
			return errno, 0
		}
	default:
		return appCoreErrnoInval, 0
	}

	// Len == 0 acts as a presence and total-size probe.
	if length == 0 {
		sz := uint64(len(data))
		if sz > 0xffffffff {
			sz = 0xffffffff
		}
		return 0, uint32(sz)
	}
	if req.LBAOrOffset >= uint64(len(data)) {
		return 0, 0
	}
	avail := uint64(len(data)) - req.LBAOrOffset
	n := length
	if n > avail {
		n = avail
	}
	copy(shared[off:off+n], data[req.LBAOrOffset:req.LBAOrOffset+n])
	return 0, uint32(n)
}
