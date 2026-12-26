// SPDX-License-Identifier: GPL-3.0-or-later

// Package usbstorage implements a bounded USB Mass Storage Bulk-Only Transport
// (BBB) and SCSI Transparent Command Set driver over usb.BusHost, exposing
// hotplugged FAT32 USB flash drives as a block.Device and *fat.Volume.
package usbstorage

import (
	"encoding/binary"
	"errors"
	"fmt"
	"runtime"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/usb"
	"github.com/fes-system/fes/platform/embedded/fesos/usbcontrol"
)

const (
	ClassMassStorage = 0x08
	SubClassSCSI     = 0x06
	ProtocolBOT      = 0x50

	cbwSignature  uint32 = 0x43425355 // "USBC"
	cswSignature  uint32 = 0x53425355 // "USBS"
	cbwSize              = 31
	cswSize              = 13
	cbwFlagDataIn byte   = 0x80

	cswStatusPassed     byte = 0
	cswStatusFailed     byte = 1
	cswStatusPhaseError byte = 2

	botIdleInterval = 100 * time.Millisecond
	botXferTimeout  = 5 * time.Second
	botBusyTimeout  = 2 * time.Second
	botMaxPacketSz  = 512
	botMinPacketSz  = 8
)

var (
	// ErrDetached reports I/O against a USB drive that has been detached or ejected.
	ErrDetached = errors.New("usbstorage: device detached")
	// ErrProtocol reports a malformed CSW or BOT phase violation.
	ErrProtocol = errors.New("usbstorage: BOT protocol error")
	// ErrCommandFailed reports a SCSI CHECK CONDITION (CSW status 1).
	ErrCommandFailed = errors.New("usbstorage: SCSI command failed")
	// ErrUnsupported reports unsupported MSC descriptors or non-512-byte media.
	ErrUnsupported = errors.New("usbstorage: unsupported USB mass storage device")
)

// FindMSCInterface locates an alternate-zero Mass Storage / SCSI Transparent /
// Bulk-Only Transport interface with usable Bulk-IN and Bulk-OUT endpoints.
func FindMSCInterface(dev usb.BusDevice) (usb.InterfaceDescriptor, usb.EndpointDescriptor, usb.EndpointDescriptor, bool) {
	iface, ok := dev.Config.FindInterface(ClassMassStorage, SubClassSCSI, ProtocolBOT)
	if !ok {
		return usb.InterfaceDescriptor{}, usb.EndpointDescriptor{}, usb.EndpointDescriptor{}, false
	}
	inEP, okIn := iface.FindEndpoint(usb.TransferBulk, true)
	outEP, okOut := iface.FindEndpoint(usb.TransferBulk, false)
	if !okIn || !okOut {
		return usb.InterfaceDescriptor{}, usb.EndpointDescriptor{}, usb.EndpointDescriptor{}, false
	}
	if inEP.MaxPacketSize < botMinPacketSz || inEP.MaxPacketSize > botMaxPacketSz {
		return usb.InterfaceDescriptor{}, usb.EndpointDescriptor{}, usb.EndpointDescriptor{}, false
	}
	if outEP.MaxPacketSize < botMinPacketSz || outEP.MaxPacketSize > botMaxPacketSz {
		return usb.InterfaceDescriptor{}, usb.EndpointDescriptor{}, usb.EndpointDescriptor{}, false
	}
	return iface, inEP, outEP, true
}

type botError struct {
	status  byte
	residue uint32
}

func (e botError) Error() string {
	return fmt.Sprintf("%s (status=%d residue=%d)", ErrCommandFailed, e.status, e.residue)
}

func (e botError) Unwrap() error { return ErrCommandFailed }

type botTransport struct {
	bus      usb.BusHost
	addr     uint8
	ifaceNum uint8
	inEP     usb.EndpointDescriptor
	outEP    usb.EndpointDescriptor
	inPipe   usb.Pipe
	outPipe  usb.Pipe
	now      func() time.Time
	nextTag  uint32
	detached bool
	closed   bool
	pktBuf   [botMaxPacketSz]byte
	cbwBuf   [cbwSize]byte
	cswBuf   [cswSize]byte
}

func openBOT(bus usb.BusHost, dev usb.BusDevice, now func() time.Time) (*botTransport, error) {
	if bus == nil {
		return nil, errors.New("usbstorage: nil bus host")
	}
	if now == nil {
		now = time.Now
	}
	iface, inEP, outEP, ok := FindMSCInterface(dev)
	if !ok {
		return nil, ErrUnsupported
	}
	t := &botTransport{
		bus:      bus,
		addr:     dev.Address,
		ifaceNum: iface.Number,
		inEP:     inEP,
		outEP:    outEP,
		now:      now,
		nextTag:  1,
	}
	// Reset both endpoints to DATA0 before opening pipes so host and device
	// toggles match cleanly after attach or prior resets.
	_, _ = t.controlTransfer(0x02, 0x01, 0, uint16(inEP.Address), nil)
	_, _ = t.controlTransfer(0x02, 0x01, 0, uint16(outEP.Address), nil)

	inPipe, err := t.openPipe(inEP)
	if err != nil {
		return nil, err
	}
	outPipe, err := t.openPipe(outEP)
	if err != nil {
		_ = t.closePipe(inPipe)
		return nil, err
	}
	t.inPipe = inPipe
	t.outPipe = outPipe
	t.inPipe.SetIntervalOverride(botIdleInterval)
	return t, nil
}

func (t *botTransport) isGoneErr(err error) bool {
	if err == nil {
		return false
	}
	if errors.Is(err, ErrDetached) || errors.Is(err, usbcontrol.ErrRetired) || errors.Is(err, usbcontrol.ErrTransition) {
		return true
	}
	return strings.Contains(err.Error(), "device detached") || strings.Contains(err.Error(), "unknown device")
}

func (t *botTransport) waitBusy(deadline time.Time) error {
	if !t.now().Before(deadline) {
		return usbcontrol.ErrBusy
	}
	runtime.Gosched()
	return nil
}

func (t *botTransport) controlTransfer(reqType, req byte, value, index uint16, data []byte) (int, error) {
	deadline := t.now().Add(botBusyTimeout)
	for {
		if t.detached {
			return 0, ErrDetached
		}
		n, err := t.bus.ControlTransfer(t.addr, reqType, req, value, index, data)
		if errors.Is(err, usbcontrol.ErrBusy) {
			if wErr := t.waitBusy(deadline); wErr != nil {
				return n, wErr
			}
			continue
		}
		if t.isGoneErr(err) {
			t.detached = true
			return n, ErrDetached
		}
		return n, err
	}
}

func (t *botTransport) openPipe(ep usb.EndpointDescriptor) (usb.Pipe, error) {
	deadline := t.now().Add(botBusyTimeout)
	for {
		if t.detached {
			return nil, ErrDetached
		}
		p, err := t.bus.OpenPipe(t.addr, ep)
		if errors.Is(err, usbcontrol.ErrBusy) {
			if wErr := t.waitBusy(deadline); wErr != nil {
				return nil, wErr
			}
			continue
		}
		if t.isGoneErr(err) {
			t.detached = true
			return nil, ErrDetached
		}
		return p, err
	}
}

func (t *botTransport) closePipe(p usb.Pipe) error {
	if p == nil {
		return nil
	}
	deadline := t.now().Add(botBusyTimeout)
	for {
		err := p.Close()
		if errors.Is(err, usbcontrol.ErrBusy) {
			if wErr := t.waitBusy(deadline); wErr != nil {
				return wErr
			}
			continue
		}
		return err
	}
}

func (t *botTransport) close() error {
	if t.closed {
		return nil
	}
	t.closed = true
	var firstErr error
	if t.inPipe != nil {
		if err := t.closePipe(t.inPipe); err != nil && firstErr == nil {
			firstErr = err
		}
		t.inPipe = nil
	}
	if t.outPipe != nil {
		if err := t.closePipe(t.outPipe); err != nil && firstErr == nil {
			firstErr = err
		}
		t.outPipe = nil
	}
	return firstErr
}

func (t *botTransport) clearHaltAndReopen(inDir bool) error {
	var ep usb.EndpointDescriptor
	var old usb.Pipe
	if inDir {
		ep = t.inEP
		old = t.inPipe
		t.inPipe = nil
	} else {
		ep = t.outEP
		old = t.outPipe
		t.outPipe = nil
	}
	_ = t.closePipe(old)
	if _, err := t.controlTransfer(0x02, 0x01, 0, uint16(ep.Address), nil); err != nil {
		return err
	}
	p, err := t.openPipe(ep)
	if err != nil {
		return err
	}
	if inDir {
		t.inPipe = p
	} else {
		t.outPipe = p
	}
	return nil
}

func (t *botTransport) massStorageReset() error {
	if t.detached {
		return ErrDetached
	}
	// USB MSC BOT §3.1 Bulk-Only Mass Storage Reset.
	if _, err := t.controlTransfer(0x21, 0xff, 0, uint16(t.ifaceNum), nil); err != nil {
		return err
	}
	if err := t.clearHaltAndReopen(true); err != nil {
		return err
	}
	if err := t.clearHaltAndReopen(false); err != nil {
		return err
	}
	return nil
}

func (t *botTransport) serviceBus() error {
	err := t.bus.Service()
	if errors.Is(err, usbcontrol.ErrBusy) {
		runtime.Gosched()
		return nil
	}
	if t.isGoneErr(err) {
		t.detached = true
		return ErrDetached
	}
	return err
}

func (t *botTransport) writeAll(data []byte, deadline time.Time) (int, error) {
	if t.outPipe == nil {
		return 0, ErrDetached
	}
	mps := int(t.outEP.MaxPacketSize)
	written := 0
	for written < len(data) {
		if t.detached {
			return written, ErrDetached
		}
		if !t.now().Before(deadline) {
			return written, errors.New("usbstorage: bulk OUT timeout")
		}
		chunk := min(mps, len(data)-written)
		for {
			err := t.outPipe.Write(data[written : written+chunk])
			if errors.Is(err, usbcontrol.ErrBusy) {
				if wErr := t.waitBusy(deadline); wErr != nil {
					return written, wErr
				}
				continue
			}
			if err != nil {
				if t.isGoneErr(err) {
					t.detached = true
					return written, ErrDetached
				}
				return written, err
			}
			break
		}
		for {
			if t.detached {
				return written, ErrDetached
			}
			if !t.now().Before(deadline) {
				return written, errors.New("usbstorage: bulk OUT completion timeout")
			}
			if err := t.serviceBus(); err != nil {
				return written, err
			}
			done, err := t.outPipe.WriteDone()
			if errors.Is(err, usbcontrol.ErrBusy) {
				runtime.Gosched()
				continue
			}
			if err != nil {
				if t.isGoneErr(err) {
					t.detached = true
					return written, ErrDetached
				}
				return written, err
			}
			if done {
				break
			}
			runtime.Gosched()
		}
		written += chunk
	}
	return written, nil
}

func (t *botTransport) readExactOrShort(dst []byte, deadline time.Time) (int, error) {
	if t.inPipe == nil {
		return 0, ErrDetached
	}
	mps := int(t.inEP.MaxPacketSize)
	got := 0
	for got < len(dst) {
		if t.detached {
			return got, ErrDetached
		}
		if !t.now().Before(deadline) {
			return got, errors.New("usbstorage: bulk IN timeout")
		}
		if err := t.serviceBus(); err != nil {
			return got, err
		}
		n, err := t.inPipe.PollInto(t.pktBuf[:mps])
		if errors.Is(err, usbcontrol.ErrBusy) {
			runtime.Gosched()
			continue
		}
		if err != nil {
			if t.isGoneErr(err) {
				t.detached = true
				return got, ErrDetached
			}
			return got, err
		}
		if n == 0 {
			runtime.Gosched()
			continue
		}
		copied := copy(dst[got:], t.pktBuf[:n])
		got += copied
		if n < mps {
			break
		}
	}
	return got, nil
}

func (t *botTransport) readCSW(tag uint32, deadline time.Time) (byte, uint32, error) {
	attemptRead := func() (int, error) {
		got := 0
		for got < cswSize {
			n, err := t.readExactOrShort(t.cswBuf[got:], deadline)
			got += n
			if err != nil {
				return got, err
			}
			if n == 0 {
				break
			}
		}
		return got, nil
	}

	got, err := attemptRead()
	if errors.Is(err, usb.ErrStall) {
		if rErr := t.clearHaltAndReopen(true); rErr != nil {
			return 0, 0, rErr
		}
		got, err = attemptRead()
	}
	if err != nil {
		return 0, 0, err
	}
	if got != cswSize {
		return 0, 0, fmt.Errorf("%w: short CSW (%d bytes)", ErrProtocol, got)
	}
	sig := binary.LittleEndian.Uint32(t.cswBuf[0:4])
	cswTag := binary.LittleEndian.Uint32(t.cswBuf[4:8])
	residue := binary.LittleEndian.Uint32(t.cswBuf[8:12])
	status := t.cswBuf[12]
	if sig != cswSignature || cswTag != tag || status > cswStatusPhaseError {
		return 0, 0, fmt.Errorf("%w: invalid CSW sig=%#x tag=%#x (want %#x) status=%d", ErrProtocol, sig, cswTag, tag, status)
	}
	return status, residue, nil
}

// command executes a single BOT CBW -> optional Data -> CSW exchange.
func (t *botTransport) command(cdb []byte, dataIn bool, data []byte) (int, error) {
	if t.closed || t.detached {
		return 0, ErrDetached
	}
	if len(cdb) == 0 || len(cdb) > 16 {
		return 0, fmt.Errorf("%w: invalid CDB length %d", ErrProtocol, len(cdb))
	}
	if t.inPipe != nil {
		t.inPipe.SetIntervalOverride(0)
		defer func() {
			if t.inPipe != nil && !t.closed && !t.detached {
				t.inPipe.SetIntervalOverride(botIdleInterval)
			}
		}()
	}

	tag := t.nextTag
	t.nextTag++
	if t.nextTag == 0 {
		t.nextTag = 1
	}

	var flags byte
	if dataIn && len(data) > 0 {
		flags = cbwFlagDataIn
	}
	clear(t.cbwBuf[:])
	binary.LittleEndian.PutUint32(t.cbwBuf[0:4], cbwSignature)
	binary.LittleEndian.PutUint32(t.cbwBuf[4:8], tag)
	binary.LittleEndian.PutUint32(t.cbwBuf[8:12], uint32(len(data)))
	t.cbwBuf[12] = flags
	t.cbwBuf[13] = 0 // LUN 0
	t.cbwBuf[14] = byte(len(cdb))
	copy(t.cbwBuf[15:], cdb)

	deadline := t.now().Add(botXferTimeout)
	if _, err := t.writeAll(t.cbwBuf[:], deadline); err != nil {
		if errors.Is(err, usb.ErrStall) {
			_ = t.massStorageReset()
		}
		return 0, err
	}

	transferred := 0
	if len(data) > 0 {
		var dataErr error
		if dataIn {
			transferred, dataErr = t.readExactOrShort(data, deadline)
		} else {
			transferred, dataErr = t.writeAll(data, deadline)
		}
		if dataErr != nil {
			if errors.Is(dataErr, usb.ErrStall) {
				if rErr := t.clearHaltAndReopen(dataIn); rErr != nil {
					return transferred, rErr
				}
			} else {
				return transferred, dataErr
			}
		}
	}

	status, residue, err := t.readCSW(tag, deadline)
	if err != nil {
		if !errors.Is(err, ErrDetached) {
			_ = t.massStorageReset()
		}
		return transferred, err
	}
	switch status {
	case cswStatusPassed:
		return transferred, nil
	case cswStatusFailed:
		return transferred, botError{status: status, residue: residue}
	case cswStatusPhaseError:
		_ = t.massStorageReset()
		return transferred, fmt.Errorf("%w: phase error (tag=%d)", ErrProtocol, tag)
	default:
		_ = t.massStorageReset()
		return transferred, fmt.Errorf("%w: unknown status %d", ErrProtocol, status)
	}
}
