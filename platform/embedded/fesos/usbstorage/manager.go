// SPDX-License-Identifier: GPL-3.0-or-later

package usbstorage

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
)

const defaultCacheSectors = 64

// DriveStatus summarizes the single supervised USB Mass Storage slot (/usb0).
type DriveStatus struct {
	Present    bool
	Mounted    bool
	Ejected    bool
	Address    uint8
	Vendor     string
	Product    string
	Label      string
	TotalBytes uint64
	FreeBytes  uint64
	Writable   bool
	Error      string
}

// Config configures optional callbacks for Manager.
type Config struct {
	Now          func() time.Time
	CacheSectors int
	OnEvent      func(event string, status DriveStatus)
}

type busEventKind uint8

const (
	evAttach busEventKind = iota + 1
	evDetach
)

type queuedEvent struct {
	kind busEventKind
	gen  uint64
	dev  usb.BusDevice
	addr uint8
}

// Manager supervises up to one hotpluggable FAT32 USB Mass Storage drive (/usb0).
// HandleBusEvent is strictly non-blocking so it is safe to call from usbhub.Hub.Service.
type Manager struct {
	bus usb.BusHost
	cfg Config

	mu        sync.Mutex
	gen       uint64
	active    bool
	addr      uint8
	ejected   bool
	dev       *Device
	vol       *fat.Volume
	status    DriveStatus
	closed    bool
	workCh    chan queuedEvent
	doneCh    chan struct{}
	closeOnce sync.Once
}

// NewManager constructs a Manager bound to bus and starts its single background worker.
func NewManager(bus usb.BusHost, cfg Config) *Manager {
	if cfg.Now == nil {
		cfg.Now = time.Now
	}
	if cfg.CacheSectors <= 0 {
		cfg.CacheSectors = defaultCacheSectors
	}
	m := &Manager{
		bus:    bus,
		cfg:    cfg,
		workCh: make(chan queuedEvent, 8),
		doneCh: make(chan struct{}),
	}
	go m.worker()
	return m
}

func (m *Manager) notify(event string, st DriveStatus) {
	if m.cfg.OnEvent != nil {
		m.cfg.OnEvent(event, st)
	}
}

// HandleBusEvent observes dynamic USB attach/detach events without blocking.
func (m *Manager) HandleBusEvent(ev usb.HostEvent) {
	if m == nil {
		return
	}
	switch ev.Kind {
	case usb.DeviceAttached:
		if _, _, _, ok := FindMSCInterface(ev.Device); !ok {
			return
		}
		m.mu.Lock()
		if m.closed || m.active {
			m.mu.Unlock()
			return
		}
		gen := m.gen
		m.mu.Unlock()
		select {
		case m.workCh <- queuedEvent{kind: evAttach, gen: gen, dev: ev.Device}:
		default:
		}
	case usb.DeviceDetached:
		addr := ev.Device.Address
		if addr == 0 {
			return
		}
		var notifySt *DriveStatus
		m.mu.Lock()
		if m.closed {
			m.mu.Unlock()
			return
		}
		if m.active && m.addr == addr {
			m.gen++
			if m.dev != nil {
				m.dev.MarkDetached()
			}
			m.active = false
			m.addr = 0
			m.ejected = false
			m.vol = nil
			m.status = DriveStatus{}
			st := m.status
			notifySt = &st
		}
		m.mu.Unlock()
		if notifySt != nil {
			m.notify("detached", *notifySt)
		}
		select {
		case m.workCh <- queuedEvent{kind: evDetach, addr: addr}:
		default:
		}
	}
}

func (m *Manager) worker() {
	defer close(m.doneCh)
	for ev := range m.workCh {
		switch ev.kind {
		case evAttach:
			m.handleAttach(ev.gen, ev.dev)
		case evDetach:
			m.handleDetachCleanup(ev.addr)
		}
	}
	m.shutdownActive()
}

func (m *Manager) handleAttach(gen uint64, busDev usb.BusDevice) {
	m.mu.Lock()
	if m.closed || m.active || gen != m.gen {
		// Ignore stale pre-detach events, duplicates, or extra drives while /usb0 is occupied.
		m.mu.Unlock()
		return
	}
	m.active = true
	m.addr = busDev.Address
	m.ejected = false
	m.status = DriveStatus{
		Present: true,
		Address: busDev.Address,
	}
	m.mu.Unlock()

	dev, err := OpenDevice(m.bus, busDev, m.cfg.Now)
	if err != nil {
		m.mu.Lock()
		if m.active && m.addr == busDev.Address {
			m.status.Error = err.Error()
			st := m.status
			m.mu.Unlock()
			m.notify("error", st)
			return
		}
		m.mu.Unlock()
		return
	}

	m.mu.Lock()
	if m.closed || !m.active || m.addr != busDev.Address || m.ejected {
		m.mu.Unlock()
		_ = dev.Close()
		return
	}
	m.dev = dev
	m.status.Vendor = dev.Vendor()
	m.status.Product = dev.Product()
	m.mu.Unlock()

	cached, err := block.NewCache(dev, block.CacheConfig{Capacity: m.cfg.CacheSectors})
	if err != nil {
		m.setMountError(busDev.Address, err)
		return
	}
	vol, err := fat.Mount(cached)
	if err != nil {
		m.setMountError(busDev.Address, err)
		return
	}
	if m.cfg.Now != nil {
		vol.SetClock(m.cfg.Now)
	}
	statsCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	fsStats, statsErr := vol.StatFS(statsCtx)
	cancel()

	m.mu.Lock()
	if m.closed || !m.active || m.addr != busDev.Address || m.ejected {
		m.mu.Unlock()
		_ = dev.Close()
		return
	}
	m.vol = vol
	m.status.Mounted = true
	m.status.Writable = !dev.ReadOnly()
	m.status.Error = ""
	if statsErr == nil {
		m.status.Label = fsStats.Label
		m.status.TotalBytes = fsStats.TotalBytes
		m.status.FreeBytes = fsStats.FreeBytes
	} else {
		m.status.TotalBytes = dev.SectorCount() * block.SectorSize
	}
	st := m.status
	m.mu.Unlock()
	m.notify("mounted", st)
}

func (m *Manager) setMountError(addr uint8, err error) {
	m.mu.Lock()
	if m.active && m.addr == addr {
		m.status.Mounted = false
		m.status.Error = err.Error()
		st := m.status
		m.mu.Unlock()
		m.notify("error", st)
		return
	}
	m.mu.Unlock()
}

func (m *Manager) handleDetachCleanup(addr uint8) {
	m.mu.Lock()
	if m.active && m.addr != addr {
		m.mu.Unlock()
		return
	}
	dev := m.dev
	m.dev = nil
	if m.addr == addr {
		m.active = false
		m.addr = 0
		m.ejected = false
		m.vol = nil
		m.status = DriveStatus{}
	}
	m.mu.Unlock()
	if dev != nil {
		_ = dev.Close()
	}
}

func (m *Manager) shutdownActive() {
	m.mu.Lock()
	dev := m.dev
	m.active = false
	m.addr = 0
	m.ejected = false
	m.dev = nil
	m.vol = nil
	m.status = DriveStatus{}
	m.mu.Unlock()
	if dev != nil {
		_ = dev.Flush()
		_ = dev.Close()
	}
}

// MountedVolume returns the currently mounted FAT32 volume for /usb0, if any.
func (m *Manager) MountedVolume() (*fat.Volume, bool) {
	if m == nil {
		return nil, false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.active || m.ejected || m.vol == nil {
		return nil, false
	}
	return m.vol, true
}

// Status returns a snapshot of the /usb0 USB Mass Storage slot.
func (m *Manager) Status() DriveStatus {
	if m == nil {
		return DriveStatus{}
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.status
}

// Eject flushes pending writes, unmounts /usb0, and closes pipes. The drive
// remains ignored until it is physically detached and re-attached.
func (m *Manager) Eject(ctx context.Context) error {
	if m == nil {
		return errors.New("usbstorage: unavailable")
	}
	_ = ctx
	m.mu.Lock()
	if !m.active || m.ejected {
		m.mu.Unlock()
		return errors.New("usbstorage: no mounted USB drive at /usb0")
	}
	dev := m.dev
	m.vol = nil
	m.ejected = true
	m.status.Mounted = false
	m.status.Ejected = true
	m.status.Error = ""
	st := m.status
	m.mu.Unlock()

	var firstErr error
	if dev != nil {
		if err := dev.Flush(); err != nil && firstErr == nil {
			firstErr = err
		}
		if err := dev.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	m.notify("ejected", st)
	return firstErr
}

// Close stops the worker goroutine, flushes any mounted volume, and closes pipes.
func (m *Manager) Close() {
	if m == nil {
		return
	}
	m.closeOnce.Do(func() {
		m.mu.Lock()
		m.closed = true
		m.mu.Unlock()
		close(m.workCh)
		<-m.doneCh
	})
}
