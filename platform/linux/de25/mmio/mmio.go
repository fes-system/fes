// SPDX-License-Identifier: GPL-3.0-or-later
//go:build linux

// Package mmio provides a page-aligned Linux /dev/mem mapper and bounded DE25 register adapters.
package mmio

import (
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"unsafe"

	"golang.org/x/sys/unix"
)

const (
	// DE25LWH2FBase is the architectural lightweight HPS-to-FPGA bridge physical base.
	DE25LWH2FBase uint64 = 0x20000000
	// DefaultDevMemPath is the Linux physical memory character device.
	DefaultDevMemPath = "/dev/mem"
)

var (
	// ErrClosed reports access after Close was called (or after a sticky Close failure).
	ErrClosed = errors.New("mmio: mapping lifetime has ended")
	// ErrUnaligned reports an offset or address that is not 4-byte aligned.
	ErrUnaligned = errors.New("mmio: unaligned 32-bit access")
	// ErrOutOfBounds reports an access outside a bounded peripheral register allowlist.
	ErrOutOfBounds = errors.New("mmio: offset outside allowed register window")
	// ErrInvalidPageSize reports a non-power-of-two or <4096 host page size.
	ErrInvalidPageSize = errors.New("mmio: invalid page size")
)

// SysOps abstracts Linux /dev/mem open, mmap, munmap, and aligned 32-bit access.
type SysOps interface {
	PageSize() int
	Open() (int, error)
	Close(fd int) error
	Map(fd int, page uint64, length int) ([]byte, error)
	Unmap(mapping []byte) error
	Read32(mapping []byte, within int) (uint32, error)
	Write32(mapping []byte, within int, value uint32) error
}

type unixOps struct{}

func (unixOps) PageSize() int {
	return unix.Getpagesize()
}

func (unixOps) Open() (int, error) {
	return unix.Open(DefaultDevMemPath, unix.O_RDWR|unix.O_SYNC|unix.O_CLOEXEC, 0)
}

func (unixOps) Close(fd int) error {
	return unix.Close(fd)
}

func (unixOps) Map(fd int, page uint64, length int) ([]byte, error) {
	return unix.Mmap(fd, int64(page), length, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
}

func (unixOps) Unmap(mapping []byte) error {
	return unix.Munmap(mapping)
}

func (unixOps) Read32(mapping []byte, within int) (uint32, error) {
	if within < 0 || within+4 > len(mapping) || within&3 != 0 {
		return 0, ErrUnaligned
	}
	ptr := (*uint32)(unsafe.Pointer(&mapping[within]))
	return atomic.LoadUint32(ptr), nil
}

func (unixOps) Write32(mapping []byte, within int, value uint32) error {
	if within < 0 || within+4 > len(mapping) || within&3 != 0 {
		return ErrUnaligned
	}
	ptr := (*uint32)(unsafe.Pointer(&mapping[within]))
	atomic.StoreUint32(ptr, value)
	return nil
}

type pageMapping struct {
	page uint64
	data []byte
}

// Mapper lazily maps physical pages from /dev/mem and serves ordered 32-bit reads/writes.
type Mapper struct {
	mu       sync.Mutex
	ops      SysOps
	pageSize uint64
	fd       int
	mappings []pageMapping
	closed   bool
	closeErr error
}

// NewMapper creates a Mapper backed by /dev/mem.
func NewMapper() *Mapper {
	return NewMapperWithOps(unixOps{})
}

// NewMapperWithOps creates a Mapper backed by ops (used in unit tests).
func NewMapperWithOps(ops SysOps) *Mapper {
	if ops == nil {
		ops = unixOps{}
	}
	ps := ops.PageSize()
	var pageSize uint64
	if ps >= 4096 && ps&(ps-1) == 0 {
		pageSize = uint64(ps)
	}
	return &Mapper{
		ops:      ops,
		pageSize: pageSize,
		fd:       -1,
	}
}

func (m *Mapper) resolveLocked(physAddr uint64) ([]byte, int, error) {
	if m.closed {
		if m.closeErr != nil {
			return nil, 0, fmt.Errorf("%w: %v", ErrClosed, m.closeErr)
		}
		return nil, 0, ErrClosed
	}
	if m.pageSize < 4096 || m.pageSize&(m.pageSize-1) != 0 {
		return nil, 0, ErrInvalidPageSize
	}
	page := physAddr &^ (m.pageSize - 1)
	within := int(physAddr - page)
	for _, existing := range m.mappings {
		if existing.page == page {
			return existing.data, within, nil
		}
	}
	if m.fd < 0 {
		fd, err := m.ops.Open()
		if err != nil {
			return nil, 0, fmt.Errorf("mmio: open /dev/mem: %w", err)
		}
		m.fd = fd
	}
	data, err := m.ops.Map(m.fd, page, int(m.pageSize))
	if err != nil {
		return nil, 0, fmt.Errorf("mmio: mmap page %#x: %w", page, err)
	}
	m.mappings = append(m.mappings, pageMapping{page: page, data: data})
	return data, within, nil
}

// Read32 reads one aligned 32-bit word from physical address physAddr.
func (m *Mapper) Read32(physAddr uint64) (uint32, error) {
	if physAddr&3 != 0 {
		return 0, fmt.Errorf("%w: read %#x", ErrUnaligned, physAddr)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mapping, within, err := m.resolveLocked(physAddr)
	if err != nil {
		return 0, err
	}
	return m.ops.Read32(mapping, within)
}

// Write32 writes one aligned 32-bit word to physical address physAddr.
func (m *Mapper) Write32(physAddr uint64, value uint32) error {
	if physAddr&3 != 0 {
		return fmt.Errorf("%w: write %#x", ErrUnaligned, physAddr)
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	mapping, within, err := m.resolveLocked(physAddr)
	if err != nil {
		return err
	}
	return m.ops.Write32(mapping, within, value)
}

// Close unmaps every cached page and closes /dev/mem once. Failures are sticky.
func (m *Mapper) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.closed {
		return m.closeErr
	}
	m.closed = true
	var firstErr error
	for _, entry := range m.mappings {
		if err := m.ops.Unmap(entry.data); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("mmio: munmap page %#x: %w", entry.page, err)
		}
	}
	m.mappings = nil
	if m.fd >= 0 {
		fd := m.fd
		m.fd = -1
		if err := m.ops.Close(fd); err != nil && firstErr == nil {
			firstErr = fmt.Errorf("mmio: close /dev/mem: %w", err)
		}
	}
	m.closeErr = firstErr
	return firstErr
}
