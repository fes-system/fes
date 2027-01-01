//go:build linux && arm64

// SPDX-License-Identifier: GPL-3.0-or-later
// Private diagnostic for one leased Linux development session. The runtime
// checks the writer lock under its lifecycle mutex before retiring the core.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"strconv"
	"sync/atomic"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/unix"

	"github.com/fes-system/fes/platform/embedded/fesos/computer/sst1"
)

type bus []byte

func (b bus) Read32(off uint32) (uint32, error) {
	switch off {
	case 0, 4, 8, 12, 16, 20, 24, 28:
		return atomic.LoadUint32((*uint32)(unsafe.Pointer(&b[off]))), nil
	}
	return 0, errors.New("bad read")
}
func (b bus) Write32(off, val uint32) error {
	switch off {
	case 8, 12, 16, 20:
		atomic.StoreUint32((*uint32)(unsafe.Pointer(&b[off])), val)
		return nil
	}
	return errors.New("bad write")
}

func bind(generation uint64, acquiring bool) (string, error) {
	c, e := net.DialTimeout("unix", "/run/mister-runtime.sock", 2*time.Second)
	if e != nil {
		return "", e
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(2 * time.Second)); err != nil {
		return "", err
	}
	request := `{"protocol":2,"operation":"status"}`
	if acquiring {
		request = `{"protocol":2,"operation":"sst1_status"}`
	}
	_, e = fmt.Fprintln(c, request)
	if e != nil {
		return "", e
	}
	return status(c, generation)
}

func status(c net.Conn, generation uint64) (string, error) {
	data, e := bufio.NewReader(c).ReadBytes('\n')
	if e != nil {
		return "", e
	}
	var s struct {
		OK         bool
		Error      *struct{ Message string }
		State      string
		Generation uint64
		Instance   string `json:"runtime_instance"`
		Active     struct {
			Package    string `json:"package_id"`
			Descriptor struct{ Core struct{ ID string } }
			Observed   struct {
				Build string `json:"build_id"`
			}
		} `json:"active_package"`
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return "", err
	}
	if !s.OK && s.Error != nil {
		return "", fmt.Errorf("%w: %s", sst1.ErrSession, s.Error.Message)
	}
	if !s.OK || s.Instance == "" || s.State != "running_development" || s.Active.Package != sst1.BridgePackage || s.Active.Descriptor.Core.ID != "fes.voodoo" || s.Active.Observed.Build != sst1.BridgeBuild || s.Generation != generation || generation == 0 {
		return "", sst1.ErrSession
	}
	return s.Instance, nil
}

// Only the runtime can map the grant. Send an immutable, size-bounded
// staging object and proof of the existing writer lease on one connection.
func stage(lock *os.File, instance string, generation uint64, records []byte) error {
	fd, err := unix.MemfdCreate("sst1", unix.MFD_CLOEXEC|unix.MFD_ALLOW_SEALING)
	if err != nil {
		return err
	}
	file := os.NewFile(uintptr(fd), "sst1")
	defer file.Close()
	if _, err := file.Write(records); err != nil {
		return err
	}
	if _, err := unix.FcntlInt(file.Fd(), unix.F_ADD_SEALS,
		unix.F_SEAL_WRITE|unix.F_SEAL_GROW|unix.F_SEAL_SHRINK|unix.F_SEAL_SEAL); err != nil {
		return err
	}
	c, err := net.DialTimeout("unix", "/run/mister-runtime.sock", 2*time.Second)
	if err != nil {
		return err
	}
	defer c.Close()
	if err := c.SetDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	request, err := json.Marshal(map[string]any{
		"protocol": 2, "operation": "sst1_stage", "runtime_instance": instance,
		"package_id": sst1.BridgePackage, "expected_generation": generation,
	})
	if err != nil {
		return err
	}
	request = append(request, '\n')
	rights := unix.UnixRights(int(lock.Fd()), fd)
	n, m, err := c.(*net.UnixConn).WriteMsgUnix(request, rights, nil)
	if err != nil {
		return err
	}
	if n != len(request) || m != len(rights) {
		return sst1.ErrSession
	}
	observed, err := status(c, generation)
	if err != nil {
		return err
	}
	if observed != instance {
		return sst1.ErrSession
	}
	return nil
}

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: sst1-receive GENERATION")
		os.Exit(2)
	}
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	gen, e := strconv.ParseUint(os.Args[1], 10, 64)
	if e != nil {
		return e
	}
	lock, e := os.OpenFile("/run/fes-sst1.lock", os.O_CREATE|os.O_RDWR|syscall.O_NOFOLLOW, 0600)
	if e != nil {
		return e
	}
	defer lock.Close()
	if err := syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		return err
	}
	// Acquire before the status snapshot. An older daemon cannot acknowledge
	// this interlock. Defers unmap the window before releasing the file.
	instance, e := bind(gen, true)
	if e != nil {
		return fmt.Errorf("acquire SST-1 session: %w", e)
	}
	f, e := os.OpenFile("/dev/mem", os.O_RDWR|syscall.O_SYNC, 0)
	if e != nil {
		return e
	}
	defer f.Close()
	const base = 0x20000000 + sst1.PeripheralOffset
	view, e := syscall.Mmap(int(f.Fd()), base&^4095, 4096, syscall.PROT_READ|syscall.PROT_WRITE, syscall.MAP_SHARED)
	if e != nil {
		return e
	}
	defer syscall.Munmap(view)
	b := bus(view[base&4095 : base&4095+sst1.Span])

	n, err := sst1.Receive(context.Background(), os.Stdin, os.Stdout, func(records []byte) error {
		if err := stage(lock, instance, gen, records); err != nil {
			return fmt.Errorf("stage %d SST-1 bytes: %w", len(records), err)
		}
		return nil
	}, func(use func(sst1.IO) error) error {
		return use(b)
	})
	if err != nil {
		return err
	}
	now, err := bind(gen, false)
	if err != nil {
		return fmt.Errorf("verify final SST-1 session: %w", err)
	}
	if now != instance {
		return sst1.ErrSession
	}
	_, err = fmt.Fprintln(os.Stdout, n)
	return err
}
