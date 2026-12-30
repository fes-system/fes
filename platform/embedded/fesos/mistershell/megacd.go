// SPDX-License-Identifier: GPL-3.0-or-later

package mistershell

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	"github.com/fes-system/fes/sources/software/corepackage"
)

const (
	// MegaCdCoreID is the package core ID for the shared Sega CD / Mega Drive / 32X port.
	MegaCdCoreID = "mister.megacd"
	// MegaCdDiscMagic identifies raw Sega CD / Mega-CD disc streams (FESMCD1\0).
	MegaCdDiscMagic = "FESMCD1\x00"
	// MegaCdBiosBytes is the required Sega CD / Mega-CD BIOS image size (128 KiB).
	MegaCdBiosBytes = 128 << 10
	// MegaCdBackupBytes is the internal Sega CD backup RAM image size (8 KiB).
	MegaCdBackupBytes = 8 << 10
	// Sega32XCartBytes is the maximum Sega 32X cartridge size (4 MiB).
	Sega32XCartBytes = 4 << 20
	// Sega32XBootBytes is the concatenated master + slave + vector boot ROM size.
	Sega32XBootBytes = 2048 + 1024 + 256
	// Sega32XStreamBytes is the maximum FESBOOT1 + 32X cartridge stream size.
	Sega32XStreamBytes = 12 + 3*8 + Sega32XBootBytes + Sega32XCartBytes

	megaCdDriveRead   uint16 = 0x34
	megaCdDriveReply  uint16 = 0x35
	megaCdLeadInFrame int32  = 150
)

type megaCdState uint8

const (
	mcdStopped  megaCdState = 0
	mcdPlaying  megaCdState = 1
	mcdSeeking  megaCdState = 2
	mcdScanning megaCdState = 3
	mcdPaused   megaCdState = 4
	mcdOpen     megaCdState = 5
	mcdInvalid  megaCdState = 7
	mcdTOC      megaCdState = 9
	mcdEnd      megaCdState = 12
)

var megaCdBootEnvelope = RawCDBoot{
	Header: []byte{
		'F', 'E', 'S', 'B', 'O', 'O', 'T', '1', 2, 0, 0, 0,
		6, 0, 0, 0, 0, 8, 0, 0, 6, 0, 0, 0, 0, 4, 0, 0,
	},
	PayloadBytes: 3072,
}

func isTowerFirmware(slot corepackage.FirmwareSlotDescriptor, cartridge bool) bool {
	if slot.Delivery != "mister-ioctl" || slot.RegionKeyed || slot.Required != cartridge {
		return false
	}
	if cartridge {
		if slot.ID != "sega32xcart" || !slices.Equal(slot.WhenExtensions, []string{".32x"}) || len(slot.Files) != 3 {
			return false
		}
	} else if slot.ID != "sega32x" || !slices.Equal(slot.WhenExtensions, []string{".cue", ".chd"}) || len(slot.Files) != 2 {
		return false
	}
	roles := [3]string{"master", "slave", "vector"}
	sizes := [3]int64{2048, 1024, 256}
	for i, f := range slot.Files {
		if f.Role != roles[i] || f.TargetIndex != 6 || !slices.Equal(f.Sizes, []int64{sizes[i]}) {
			return false
		}
	}
	return true
}

// MegaCdBoot returns the optional Sega 32X CD expansion boot envelope accepted by
// a format-6 DE25 mister.megacd descriptor, or nil if the descriptor lacks one.
func MegaCdBoot(d corepackage.Descriptor) *RawCDBoot {
	if d.Format != 6 || d.Core.ID != MegaCdCoreID ||
		d.Target.ProgrammingProfile != "de25-mister-shell-v1" ||
		d.ABI.ID != "fes.mister-shell" || d.ABI.Major != 1 ||
		d.ABI.Minor < 6 || d.Firmware == nil {
		return nil
	}
	slots := d.Firmware.Slots
	if len(slots) == 0 || len(slots) > 2 || !isTowerFirmware(slots[0], false) {
		return nil
	}
	if len(slots) == 2 && !isTowerFirmware(slots[1], true) {
		return nil
	}
	cp := megaCdBootEnvelope
	return &cp
}

// Is32XCartridgeDescriptor reports whether d declares the paired Sega 32X
// cartridge firmware slot on the shared Sega package.
func Is32XCartridgeDescriptor(d corepackage.Descriptor) bool {
	return d.Firmware != nil && len(d.Firmware.Slots) == 2 && MegaCdBoot(d) != nil
}

// MegaCdBlankBackup returns a formatted 8 KiB internal Sega CD backup RAM image.
func MegaCdBlankBackup() []byte {
	out := make([]byte, MegaCdBackupBytes)
	footer := []byte{
		'_', '_', '_', '_', '_', '_', '_', '_', '_', '_', '_', 0, 0, 0, 0, 0x40,
		0, 0x7d, 0, 0x7d, 0, 0x7d, 0, 0x7d, 0, 0, 0, 0, 0, 0, 0, 0,
		'S', 'E', 'G', 'A', '_', 'C', 'D', '_', 'R', 'O', 'M', 0, 1, 0, 0, 0,
		'R', 'A', 'M', '_', 'C', 'A', 'R', 'T', 'R', 'I', 'D', 'G', 'E', '_', '_', '_',
	}
	copy(out[len(out)-len(footer):], footer)
	return out
}

func mcdDigits(v uint32, dst []byte) {
	dst[0] = byte((v / 10) % 10)
	dst[1] = byte(v % 10)
}

func mcdMSF(frames uint32, dst []byte) {
	mcdDigits(frames/4500, dst[0:2])
	mcdDigits((frames/75)%60, dst[2:4])
	mcdDigits(frames%75, dst[4:6])
}

type megaCdDrive struct {
	media           *RawCDFile
	tracks          []CDTrack
	startTime       time.Time
	state           megaCdState
	reply           [9]byte
	lba             int32
	nextTick        uint64 // 1/75 ms units
	request         uint8
	latency         int
	scanStep        int32
	replyPending    bool
	audioPrime      bool
	lastSectorTrack int
}

func newMegaCdDrive(media *RawCDFile, now time.Time) *megaCdDrive {
	return &megaCdDrive{
		media:           media,
		tracks:          media.Tracks(),
		startTime:       now,
		state:           mcdStopped,
		request:         255,
		latency:         10,
		audioPrime:      true,
		lastSectorTrack: -1,
	}
}

func (m *megaCdDrive) mount(ctx context.Context, d *Driver, bios, backup []byte, deadline time.Time) error {
	exp := m.media.Boot()
	if len(bios) != MegaCdBiosBytes || len(backup) != MegaCdBackupBytes || (len(exp) != 0 && len(exp) != 3072) {
		return fmt.Errorf("%w: invalid Sega CD launch", computer.ErrArgument)
	}
	if _, err := d.exchange(ctx, targetUserIO, []uint16{0x39, 0}, deadline); err != nil {
		return err
	}
	if err := d.sendFile(ctx, FileEntry{Slot: 0, Extension: "ROM"}, bios, deadline); err != nil {
		return err
	}
	if _, err := d.exchange(ctx, targetFileIO, []uint16{0x55, 5}, deadline); err != nil {
		return err
	}
	if _, err := d.exchange(ctx, targetFileIO, []uint16{0x53, 0xff}, deadline); err != nil {
		return err
	}
	if err := d.sdMount(ctx, 0, uint64(len(backup)), false, deadline); err != nil {
		return err
	}
	if _, err := d.exchange(ctx, targetFileIO, []uint16{0x53, 0}, deadline); err != nil {
		return err
	}
	buf := make([]byte, len(backup))
	copy(buf, backup)
	if err := d.fixedBackup(ctx, true, true, buf, deadline); err != nil {
		return err
	}
	if len(exp) > 0 {
		words := make([]uint16, 1+len(exp)/2)
		words[0] = 0x54
		for i := 0; i < len(exp); i += 2 {
			words[1+i/2] = uint16(exp[i]) | (uint16(exp[i+1]) << 8)
		}
		if _, err := d.exchange(ctx, targetFileIO, []uint16{0x55, 6}, deadline); err != nil {
			return err
		}
		if _, err := d.exchange(ctx, targetFileIO, []uint16{0x53, 0xff}, deadline); err != nil {
			return err
		}
		sendErr := d.exchangeNoReply(ctx, targetFileIO, words, deadline)
		_, endErr := d.exchange(ctx, targetFileIO, []uint16{0x53, 0}, deadline)
		if sendErr != nil {
			return sendErr
		}
		if endErr != nil {
			return endErr
		}
	}
	return nil
}

func (m *megaCdDrive) readBackup(ctx context.Context, d *Driver, deadline time.Time) ([]byte, error) {
	snapshot := make([]byte, MegaCdBackupBytes)
	err := d.sendStatus(ctx, d.statusWords, false, 17, deadline)
	if err == nil {
		err = d.fixedBackup(ctx, true, false, snapshot, deadline)
	}
	cleared := d.status(ctx, d.statusWords, false, deadline)
	if err != nil {
		return nil, err
	}
	if cleared != nil {
		return nil, cleared
	}
	return snapshot, nil
}

func (m *megaCdDrive) trackIndex() int {
	if m.lba < 0 {
		return 0
	}
	lba := uint32(m.lba)
	idx := sort.Search(len(m.tracks), func(i int) bool {
		return lba < m.tracks[i].Pregap
	})
	if idx == 0 {
		return 0
	}
	return idx - 1
}

func (m *megaCdDrive) dataMode() bool {
	track := m.tracks[m.trackIndex()]
	return m.state != mcdPlaying || track.Data || m.lba < int32(track.Start)
}

func (m *megaCdDrive) setReply(state megaCdState, typ byte) {
	m.reply = [9]byte{}
	m.reply[0] = byte(state)
	m.reply[1] = typ
}

func (m *megaCdDrive) fillTOC() {
	index := m.trackIndex()
	track := m.tracks[index]
	sectors := int32(m.media.Sectors())
	switch m.reply[1] {
	case 0:
		mcdMSF(uint32(m.lba+megaCdLeadInFrame), m.reply[2:8])
		if track.Data {
			m.reply[8] = 4
		} else {
			m.reply[8] = 0
		}
	case 1:
		diff := m.lba - int32(track.Start)
		if diff < 0 {
			diff = -diff
		}
		mcdMSF(uint32(diff), m.reply[2:8])
		if track.Data {
			m.reply[8] = 4
		} else {
			m.reply[8] = 0
		}
	case 2:
		if m.lba == sectors {
			m.reply[2], m.reply[3] = 0xa, 0xa
		} else {
			mcdDigits(uint32(index+1), m.reply[2:4])
		}
	case 3:
		mcdMSF(uint32(sectors+megaCdLeadInFrame), m.reply[2:8])
	case 4:
		m.reply[3] = 1
		mcdDigits(uint32(len(m.tracks)), m.reply[4:6])
	}
}

func (m *megaCdDrive) seek(lba int32, play bool) {
	target := lba
	if sectors := int32(m.media.Sectors()); target > sectors {
		target = sectors
	}
	dist := target - m.lba
	if dist < 0 {
		dist = -dist
	}
	lat := int(int64(dist) * 120 / 270000)
	if play {
		lat += 11
	}
	m.latency = lat
	m.lba = target
	m.lastSectorTrack = -1
	if play {
		m.state = mcdPlaying
	} else {
		m.state = mcdSeeking
	}
	m.audioPrime = true
	m.setReply(mcdSeeking, 15)
}

func (m *megaCdDrive) command(words []uint16) {
	m.replyPending = true
	if words[2] == 0xff {
		m.state = mcdStopped
		m.lba = 0
		m.latency = 10
		m.audioPrime = true
		m.setReply(m.state, 0)
		return
	}
	var cmd [10]uint32
	for i := range cmd {
		cmd[i] = uint32((words[2+i/4] >> (4 * (i % 4))) & 15)
	}
	code := cmd[0]
	switch code {
	case 0:
		if m.latency <= 3 {
			m.reply[0] = byte(m.state)
			if m.reply[1] == 15 {
				m.setReply(m.state, 0)
			}
			if m.reply[1] <= 2 {
				m.fillTOC()
			}
		}
	case 1:
		m.state = mcdStopped
		m.setReply(m.state, 0)
	case 2:
		if m.state == mcdStopped {
			m.state = mcdTOC
		}
		typ := byte(cmd[3])
		m.setReply(m.state, typ)
		m.fillTOC()
		if typ == 5 {
			number := int(cmd[4]*10 + cmd[5])
			if number == 0 || number > len(m.tracks) {
				m.setReply(mcdInvalid, 15)
				break
			}
			track := m.tracks[number-1]
			mcdMSF(uint32(int32(track.Start)+megaCdLeadInFrame), m.reply[2:8])
			if track.Data {
				m.reply[6] |= 8
			}
			m.reply[8] = byte(number % 10)
		}
	case 3, 4:
		minutes := int32(cmd[2]*10 + cmd[3])
		seconds := int32(cmd[4]*10 + cmd[5])
		frames := int32(cmd[6]*10 + cmd[7])
		if seconds >= 60 || frames >= 75 || minutes >= 100 {
			m.setReply(mcdInvalid, 15)
			break
		}
		addr := minutes*4500 + seconds*75 + frames
		m.seek(addr-megaCdLeadInFrame, code == 3)
	case 6, 10:
		m.state = mcdPaused
		m.reply[0] = byte(m.state)
	case 7:
		m.state = mcdPlaying
		m.audioPrime = true
		m.reply[0] = byte(m.state)
	case 8, 9:
		if code == 8 {
			m.scanStep = 30
		} else {
			m.scanStep = -30
		}
		m.state = mcdScanning
		m.reply[0] = byte(m.state)
	case 11:
		number := int(cmd[2]*10 + cmd[3])
		if number < 1 {
			number = 1
		}
		if number <= len(m.tracks) {
			m.seek(int32(m.tracks[number-1].Start), true)
		} else {
			m.setReply(mcdInvalid, 15)
		}
	case 12:
		m.state = mcdTOC
		m.setReply(mcdStopped, 0)
	case 13:
		m.state = mcdOpen
		m.setReply(m.state, 0)
	default:
		m.setReply(mcdInvalid, 15)
	}
}

func (m *megaCdDrive) sendReply(ctx context.Context, d *Driver, deadline time.Time) error {
	var sum uint32
	for _, b := range m.reply {
		sum += uint32(b)
	}
	tail := uint16(((^sum & 15) << 4))
	if m.dataMode() {
		tail |= 0x100
	}
	words := []uint16{megaCdDriveReply, 0, 0, tail}
	for i, b := range m.reply {
		words[1+i/4] |= uint16(b) << ((i % 4) * 4)
	}
	return d.exchangeNoReply(ctx, targetUserIO, words, deadline)
}

func (m *megaCdDrive) sendSector(ctx context.Context, d *Driver, deadline time.Time) error {
	index := m.trackIndex()
	track := m.tracks[index]
	if !track.Data {
		ready, err := d.exchange(ctx, targetUserIO, []uint16{megaCdDriveRead, 1, 0}, deadline)
		if err != nil {
			return err
		}
		if len(ready) != 3 {
			return fmt.Errorf("%w: incomplete Mega-CD FIFO status", ErrProtocol)
		}
		if ready[2]&1 == 0 {
			return nil
		}
	}
	end := int32(m.media.Sectors())
	if index+1 < len(m.tracks) {
		end = int32(m.tracks[index+1].Pregap)
	}
	count := int32(1)
	if !track.Data && m.audioPrime && m.lba+1 < end {
		count = 2
	}
	buf := make([]byte, int(count)*RawSectorBytes)
	var msf [6]byte
	for i := int32(0); i < count; i++ {
		sector := m.lba + i
		raw := buf[int(i)*RawSectorBytes : int(i+1)*RawSectorBytes]
		if sector >= int32(track.Start) && !m.media.Read(uint32(sector), raw, 0) {
			return fmt.Errorf("%w: cannot read Mega-CD sector %d", ErrProtocol, sector)
		}
		if track.Data {
			mcdMSF(uint32(sector+megaCdLeadInFrame), msf[:])
			for j := 0; j < 3; j++ {
				raw[12+j] = (msf[2*j] << 4) | msf[2*j+1]
			}
			raw[15] = 1
		}
	}
	slot := uint16(4)
	if track.Data {
		slot = 2
	}
	if _, err := d.exchange(ctx, targetFileIO, []uint16{0x55, slot}, deadline); err != nil {
		return err
	}
	if _, err := d.exchange(ctx, targetFileIO, []uint16{0x53, 0xff}, deadline); err != nil {
		return err
	}
	words := make([]uint16, 1+len(buf)/2)
	words[0] = 0x54
	for i := 0; i+1 < len(words); i++ {
		words[i+1] = uint16(buf[2*i]) | (uint16(buf[2*i+1]) << 8)
	}
	sendErr := d.exchangeNoReply(ctx, targetFileIO, words, deadline)
	_, endErr := d.exchange(ctx, targetFileIO, []uint16{0x53, 0}, deadline)
	if sendErr != nil {
		return sendErr
	}
	if endErr != nil {
		return endErr
	}
	m.lastSectorTrack = index
	m.lba += count
	m.audioPrime = track.Data
	return nil
}

func (m *megaCdDrive) poll(ctx context.Context, d *Driver, now time.Time, deadline time.Time) error {
	resp, err := d.exchange(ctx, targetUserIO, []uint16{megaCdDriveRead, 0, 0, 0, 0}, deadline)
	if err != nil {
		return err
	}
	if len(resp) != 5 {
		return fmt.Errorf("%w: incomplete Mega-CD drive command", ErrProtocol)
	}
	if uint8(resp[0]) != m.request {
		m.request = uint8(resp[0])
		m.command(resp)
	}
	var nowMs uint64
	if now.After(m.startTime) {
		nowMs = uint64(now.Sub(m.startTime) / time.Millisecond)
	}
	tick := nowMs * 75
	if tick < m.nextTick {
		return nil
	}
	interval := uint64(1000)
	if !m.dataMode() && m.latency == 0 {
		interval = 750
	}
	if tick >= m.nextTick+interval {
		m.nextTick = tick + interval
	} else {
		m.nextTick += interval
	}
	if m.replyPending {
		if err := m.sendReply(ctx, d, deadline); err != nil {
			return err
		}
		m.replyPending = false
	}
	if m.latency > 0 {
		m.latency--
		return nil
	}
	if m.state == mcdSeeking {
		m.state = mcdPaused
	}
	if m.state == mcdScanning {
		next := m.lba + m.scanStep
		sectors := int32(m.media.Sectors())
		if next <= 0 {
			next = 0
			m.state = mcdPaused
		} else if next >= sectors {
			next = sectors
			m.state = mcdEnd
		}
		m.lba = next
	}
	if m.state != mcdPlaying {
		return nil
	}
	if m.lba == int32(m.media.Sectors()) {
		m.state = mcdEnd
		return nil
	}
	return m.sendSector(ctx, d, deadline)
}

// LoadMegaCd mounts a verified raw Sega CD / Mega-CD disc, BIOS, internal BRAM,
// and optional 32X CD expansion firmware on the shared Sega MiSTer shell port,
// then starts the background CD drive polling worker.
func (d *Driver) LoadMegaCd(ctx context.Context, bios []byte, media *RawCDFile, backup []byte, resolve OptionResolver) error {
	if d == nil || ctx == nil || media == nil || len(media.Tracks()) == 0 ||
		!media.Tracks()[0].Data || media.Tracks()[0].Start != 0 {
		return fmt.Errorf("%w: Sega CD requires a Mode 1 boot track at LBA zero", computer.ErrArgument)
	}
	if len(bios) != MegaCdBiosBytes || len(backup) != MegaCdBackupBytes {
		return fmt.Errorf("%w: invalid Sega CD launch", computer.ErrArgument)
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.wide || d.minor < 6 || !strings.EqualFold(d.coreName, "MegaCD") {
		return fmt.Errorf("%w: Sega CD needs a wide MegaCD core with file bursts", ErrIdentity)
	}
	if d.fileSent || d.psx != nil || d.megacd != nil {
		return fmt.Errorf("%w: invalid Sega CD launch: media already sent", computer.ErrArgument)
	}
	if resolve != nil {
		if err := d.configureOptions(ctx, resolve, true); err != nil {
			return err
		}
	}
	deadline := d.opDeadline(ctx, defaultMediaTimeout)
	d.fileSent = true
	expansion := len(media.Boot()) > 0
	drive := newMegaCdDrive(media, d.limits.Now())
	if err := d.status(ctx, d.statusWords, true, deadline); err != nil {
		return err
	}
	if expansion {
		if err := d.setRun(ctx, false, deadline); err != nil {
			return err
		}
	}
	if err := drive.mount(ctx, d, bios, backup, deadline); err != nil {
		return err
	}
	if expansion {
		if err := d.setRun(ctx, true, deadline); err != nil {
			return err
		}
	}
	if err := d.status(ctx, d.statusWords, false, deadline); err != nil {
		return err
	}
	d.megacd = drive
	d.psx = nil
	d.discErr = nil
	d.startDiscWorker()
	return nil
}

// Validate32XCartridge checks the FESBOOT1 + 32X ROM envelope and game digest
// before acquiring session locks or touching hardware.
func Validate32XCartridge(data []byte, baseDigest string) (Cartridge, []byte, error) {
	if len(data) == 0 || len(data) > Sega32XStreamBytes {
		return Cartridge{}, nil, fmt.Errorf("%w: invalid 32X cartridge launch", computer.ErrArgument)
	}
	cart, err := ParseCartridge(data)
	if err != nil {
		return Cartridge{}, nil, err
	}
	if len(cart.boot) != 3 ||
		cart.boot[0].index != 6 || len(cart.boot[0].data) != 2048 ||
		cart.boot[1].index != 6 || len(cart.boot[1].data) != 1024 ||
		cart.boot[2].index != 6 || len(cart.boot[2].data) != 256 {
		return Cartridge{}, nil, fmt.Errorf("%w: 32X requires master, slave and vector ROMs", computer.ErrArgument)
	}
	game := cart.game
	if len(game) < 1024 || len(game) > Sega32XCartBytes || len(game)%2 != 0 ||
		!bytes.Equal(game[0x100:0x108], []byte("SEGA 32X")) {
		return Cartridge{}, nil, fmt.Errorf("%w: invalid 32X cartridge image", computer.ErrArgument)
	}
	if baseDigest != "" {
		sum := sha256.Sum256(game)
		if hex.EncodeToString(sum[:]) != baseDigest {
			return Cartridge{}, nil, fmt.Errorf("%w: library cartridge digest changed", computer.ErrArgument)
		}
	}
	boot := make([]byte, 0, Sega32XBootBytes)
	for _, b := range cart.boot {
		boot = append(boot, b.data...)
	}
	return cart, boot, nil
}

// Load32XCartridge loads a validated Sega 32X cartridge (slot 0x40) and its
// concatenated master/slave/vector boot ROMs (slot 6) on the MegaCD shell port.
func (d *Driver) Load32XCartridge(ctx context.Context, data []byte, baseDigest string, resolve OptionResolver) error {
	if d == nil || ctx == nil {
		return computer.ErrArgument
	}
	cart, boot, err := Validate32XCartridge(data, baseDigest)
	if err != nil {
		return err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if !d.wide || d.minor < 6 || !strings.EqualFold(d.coreName, "MegaCD") {
		return fmt.Errorf("%w: 32X needs a wide MegaCD core with file bursts", ErrIdentity)
	}
	if d.fileSent || d.psx != nil || d.megacd != nil {
		return fmt.Errorf("%w: invalid 32X cartridge launch: media already sent", computer.ErrArgument)
	}
	if resolve != nil {
		if err := d.configureOptions(ctx, resolve, true); err != nil {
			return err
		}
	}
	deadline := d.opDeadline(ctx, defaultMediaTimeout)
	d.fileSent = true
	if err := d.status(ctx, d.statusWords, true, deadline); err != nil {
		return err
	}
	if err := d.setRun(ctx, false, deadline); err != nil {
		return err
	}
	if err := d.sendFile(ctx, FileEntry{Slot: 0x40}, cart.game, deadline); err != nil {
		return err
	}
	if err := d.sendFile(ctx, FileEntry{Slot: 6}, boot, deadline); err != nil {
		return err
	}
	if err := d.setRun(ctx, true, deadline); err != nil {
		return err
	}
	return d.status(ctx, d.statusWords, false, deadline)
}
