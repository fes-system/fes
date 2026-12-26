// SPDX-License-Identifier: GPL-3.0-or-later

package usbstorage

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/block"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
)

const (
	scsiTestUnitReady byte = 0x00
	scsiRequestSense  byte = 0x03
	scsiInquiry       byte = 0x12
	scsiReadCapacity  byte = 0x25
	scsiRead10        byte = 0x28
	scsiWrite10       byte = 0x2a
	scsiSyncCache10   byte = 0x35

	senseIllegalRequest byte = 0x05
	senseUnitAttention  byte = 0x06
	senseDataProtect    byte = 0x07
	senseNotReady       byte = 0x02

	maxSCSISectorsPerCmd = 16 // 8 KiB bounded transfer per SCSI READ(10)/WRITE(10)
	maxTURRetries        = 8
)

type senseData struct {
	key  byte
	asc  byte
	ascq byte
}

func (s senseData) String() string {
	return fmt.Sprintf("sense=%#x asc=%#x ascq=%#x", s.key, s.asc, s.ascq)
}

// Device exposes one attached USB Mass Storage (BOT/SCSI) drive as block.Device.
type Device struct {
	mu       sync.Mutex
	bot      *botTransport
	sectors  uint64
	readOnly bool
	vendor   string
	product  string
	revision string
	senseBuf [18]byte
}

// OpenDevice binds dev on bus, probes INQUIRY, TEST UNIT READY, and READ CAPACITY (10).
func OpenDevice(bus usb.BusHost, dev usb.BusDevice, now func() time.Time) (*Device, error) {
	bot, err := openBOT(bus, dev, now)
	if err != nil {
		return nil, err
	}
	d := &Device{bot: bot}
	if err := d.probe(); err != nil {
		_ = bot.close()
		return nil, err
	}
	return d, nil
}

func (d *Device) probe() error {
	// 1. INQUIRY (36 bytes).
	var inq [36]byte
	inqCDB := [6]byte{scsiInquiry, 0, 0, 0, byte(len(inq)), 0}
	n, err := d.bot.command(inqCDB[:], true, inq[:])
	if err != nil {
		return fmt.Errorf("usbstorage: INQUIRY: %w", err)
	}
	if n >= 36 {
		d.vendor = strings.TrimSpace(string(bytes.Trim(inq[8:16], "\x00")))
		d.product = strings.TrimSpace(string(bytes.Trim(inq[16:32], "\x00")))
		d.revision = strings.TrimSpace(string(bytes.Trim(inq[32:36], "\x00")))
	}

	// 2. TEST UNIT READY with UNIT ATTENTION / NOT READY retries.
	ready := false
	for i := 0; i < maxTURRetries; i++ {
		turCDB := [6]byte{scsiTestUnitReady}
		_, err := d.bot.command(turCDB[:], false, nil)
		if err == nil {
			ready = true
			break
		}
		if !errors.Is(err, ErrCommandFailed) {
			return fmt.Errorf("usbstorage: TEST UNIT READY: %w", err)
		}
		sense, sErr := d.requestSense()
		if sErr != nil {
			return fmt.Errorf("usbstorage: REQUEST SENSE: %w", sErr)
		}
		if sense.key == senseUnitAttention || (sense.key == senseNotReady && sense.asc == 0x04) {
			time.Sleep(100 * time.Millisecond)
			continue
		}
		return fmt.Errorf("usbstorage: unit not ready (%s)", sense)
	}
	if !ready {
		return errors.New("usbstorage: unit did not become ready")
	}

	// 3. READ CAPACITY (10).
	var capBuf [8]byte
	capCDB := [10]byte{scsiReadCapacity}
	n, err = d.bot.command(capCDB[:], true, capBuf[:])
	if errors.Is(err, ErrCommandFailed) {
		if sense, sErr := d.requestSense(); sErr == nil && sense.key == senseUnitAttention {
			n, err = d.bot.command(capCDB[:], true, capBuf[:])
		}
	}
	if err != nil {
		return fmt.Errorf("usbstorage: READ CAPACITY: %w", err)
	}
	if n < 8 {
		return fmt.Errorf("%w: short READ CAPACITY (%d bytes)", ErrProtocol, n)
	}
	lastLBA := binary.BigEndian.Uint32(capBuf[0:4])
	blkSize := binary.BigEndian.Uint32(capBuf[4:8])
	if blkSize != block.SectorSize {
		return fmt.Errorf("%w: unsupported sector size %d", ErrUnsupported, blkSize)
	}
	if lastLBA == 0 || lastLBA == 0xffffffff {
		return fmt.Errorf("%w: unsupported capacity lastLBA=%#x", ErrUnsupported, lastLBA)
	}
	d.sectors = uint64(lastLBA) + 1
	return nil
}

func (d *Device) requestSense() (senseData, error) {
	cdb := [6]byte{scsiRequestSense, 0, 0, 0, byte(len(d.senseBuf)), 0}
	n, err := d.bot.command(cdb[:], true, d.senseBuf[:])
	if err != nil {
		return senseData{}, err
	}
	if n < 14 {
		return senseData{}, fmt.Errorf("%w: short REQUEST SENSE (%d bytes)", ErrProtocol, n)
	}
	return senseData{
		key:  d.senseBuf[2] & 0x0f,
		asc:  d.senseBuf[12],
		ascq: d.senseBuf[13],
	}, nil
}

// Vendor returns the SCSI INQUIRY vendor string.
func (d *Device) Vendor() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.vendor
}

// Product returns the SCSI INQUIRY product string.
func (d *Device) Product() string {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.product
}

// ReadOnly reports whether the drive returned DATA PROTECT on write.
func (d *Device) ReadOnly() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.readOnly
}

// SectorCount implements block.Device.
func (d *Device) SectorCount() uint64 {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.sectors
}

// ReadSectors implements block.Device using chunked SCSI READ (10).
func (d *Device) ReadSectors(lba uint64, dst []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.bot.detached || d.bot.closed {
		return ErrDetached
	}
	if err := block.CheckRange(d.sectors, lba, len(dst)); err != nil {
		return err
	}
	if len(dst) == 0 {
		return nil
	}
	totalSectors := len(dst) / block.SectorSize
	done := 0
	for done < totalSectors {
		chunk := min(maxSCSISectorsPerCmd, totalSectors-done)
		curLBA := lba + uint64(done)
		if curLBA > 0xffffffff {
			return block.ErrBounds
		}
		var cdb [10]byte
		cdb[0] = scsiRead10
		binary.BigEndian.PutUint32(cdb[2:6], uint32(curLBA))
		binary.BigEndian.PutUint16(cdb[7:9], uint16(chunk))
		buf := dst[done*block.SectorSize : (done+chunk)*block.SectorSize]

		n, err := d.bot.command(cdb[:], true, buf)
		if errors.Is(err, ErrCommandFailed) {
			if sense, sErr := d.requestSense(); sErr == nil && sense.key == senseUnitAttention {
				n, err = d.bot.command(cdb[:], true, buf)
			} else if sErr == nil {
				return fmt.Errorf("usbstorage: READ(10) lba=%d count=%d: %s", curLBA, chunk, sense)
			}
		}
		if err != nil {
			return err
		}
		if n != len(buf) {
			return fmt.Errorf("%w: short READ(10) (%d != %d)", ErrProtocol, n, len(buf))
		}
		done += chunk
	}
	return nil
}

// WriteSectors implements block.Device using chunked SCSI WRITE (10).
func (d *Device) WriteSectors(lba uint64, src []byte) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.bot.detached || d.bot.closed {
		return ErrDetached
	}
	if d.readOnly {
		return block.ErrReadOnly
	}
	if err := block.CheckRange(d.sectors, lba, len(src)); err != nil {
		return err
	}
	if len(src) == 0 {
		return nil
	}
	totalSectors := len(src) / block.SectorSize
	done := 0
	for done < totalSectors {
		chunk := min(maxSCSISectorsPerCmd, totalSectors-done)
		curLBA := lba + uint64(done)
		if curLBA > 0xffffffff {
			return block.ErrBounds
		}
		var cdb [10]byte
		cdb[0] = scsiWrite10
		binary.BigEndian.PutUint32(cdb[2:6], uint32(curLBA))
		binary.BigEndian.PutUint16(cdb[7:9], uint16(chunk))
		buf := src[done*block.SectorSize : (done+chunk)*block.SectorSize]

		n, err := d.bot.command(cdb[:], false, buf)
		if errors.Is(err, ErrCommandFailed) {
			sense, sErr := d.requestSense()
			if sErr == nil && sense.key == senseDataProtect {
				d.readOnly = true
				return block.ErrReadOnly
			}
			if sErr == nil && sense.key == senseUnitAttention {
				n, err = d.bot.command(cdb[:], false, buf)
				if errors.Is(err, ErrCommandFailed) {
					if sense2, sErr2 := d.requestSense(); sErr2 == nil && sense2.key == senseDataProtect {
						d.readOnly = true
						return block.ErrReadOnly
					}
				}
			} else if sErr == nil {
				return fmt.Errorf("usbstorage: WRITE(10) lba=%d count=%d: %s", curLBA, chunk, sense)
			}
		}
		if err != nil {
			return err
		}
		if n != len(buf) {
			return fmt.Errorf("%w: short WRITE(10) (%d != %d)", ErrProtocol, n, len(buf))
		}
		done += chunk
	}
	return nil
}

// Flush implements block.Device via SYNCHRONIZE CACHE (10), tolerating
// ILLEGAL REQUEST from flash drives that do not implement the command.
func (d *Device) Flush() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.bot.detached || d.bot.closed {
		return ErrDetached
	}
	var cdb [10]byte
	cdb[0] = scsiSyncCache10
	_, err := d.bot.command(cdb[:], false, nil)
	if err == nil {
		return nil
	}
	if errors.Is(err, ErrCommandFailed) {
		sense, sErr := d.requestSense()
		if sErr == nil && sense.key == senseIllegalRequest {
			return nil
		}
		if sErr == nil {
			return fmt.Errorf("usbstorage: SYNCHRONIZE CACHE: %s", sense)
		}
	}
	return err
}

// MarkDetached immediately prevents further USB I/O without waiting for pipe close.
func (d *Device) MarkDetached() {
	d.mu.Lock()
	d.bot.detached = true
	d.mu.Unlock()
}

// Close releases the underlying USB pipes.
func (d *Device) Close() error {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.bot.close()
}
