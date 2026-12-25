package pack

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash/crc32"
	"os"
	"path/filepath"
	"testing"
)

func loadFesCore(t *testing.T) *ABIFile {
	t.Helper()
	abi, err := LoadABI(filepath.Join(repoRoot(t), "packages", "abi", "fes_core.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	return abi
}

func TestFesCoreV2Contract(t *testing.T) {
	abi := loadFesCore(t)
	if abi.ID != "fes.core" || abi.Tag != 6 || abi.Major != 2 || abi.Minor != 0 {
		t.Fatalf("ABI identity %s tag %d %d.%d", abi.ID, abi.Tag, abi.Major, abi.Minor)
	}
	for name, want := range map[string]uint32{
		"FesCoreSignature":                      0xf5000000,
		"FesCoreAbiTag":                         6,
		"FesCoreAbiMajor":                       2,
		"FesCoreAbiMinor":                       0,
		"FesCoreIdentityCapWordCountIndex":      7,
		"FesCoreIdentityBuildIDStartIndex":      8,
		"FesCoreIdentityBaseWordCount":          16,
		"FesCoreIdentityCapabilitiesStartIndex": 16,
		"FesCoreIdentityCapWordCount":           4,
		"FesCoreIdentityMaxCapWords":            16,
		"FesCoreIdentityWordCount":              20,
		"FesCoreOpcodeIdentity":                 1,
		"FesCoreOpcodeExecution":                2,
		"FesCoreOpcodeVideoInfo":                3,
		"FesCoreOpcodeGamepadButtons":           4,
		"FesCoreOpcodeGamepadAnalog":            5,
		"FesCoreOpcodeKeypadState":              6,
		"FesCoreOpcodeKeyboardHid":              7,
		"FesCoreOpcodeKeyboardEvent":            8,
		"FesCoreOpcodeKeyboardStatus":           9,
		"FesCoreOpcodePointerRelative":          10,
		"FesCoreOpcodePointerAbsolute":          11,
		"FesCoreOpcodeOverlayInfo":              18,
		"FesCoreOpcodeOverlayConfigure":         19,
		"FesCoreOpcodeOverlayControl":           20,
		"FesCoreOpcodeOverlaySubmit":            21,
		"FesCoreOpcodeBlitControl":              22,
		"FesCoreOpcodeHostAudio":                23,
		"FesCoreOpcodeMediaInfo":                32,
		"FesCoreOpcodeMediaBegin":               33,
		"FesCoreOpcodeMediaChunk":               34,
		"FesCoreOpcodeMediaData":                35,
		"FesCoreOpcodeMediaCommit":              36,
		"FesCoreOpcodeMediaEject":               37,
		"FesCoreOpcodeMediaSnapshotInfo":        38,
		"FesCoreOpcodeMediaSnapshotControl":     39,
		"FesCoreOpcodeMediaSnapshotChunk":       40,
		"FesCoreOpcodeMediaSnapshotData":        41,
		"FesCoreOpcodeBlockInfo":                48,
		"FesCoreOpcodeBlockControl":             49,
		"FesCoreOpcodeBlockCommit":              50,
		"FesCoreOpcodeBlockDirty":               51,
		"FesCoreOpcodePersistInfo":              56,
		"FesCoreOpcodePersistControl":           57,
		"FesCoreOpcodePersistRead":              58,
		"FesCoreOpcodePersistWrite":             59,
		"FesCoreOpcodeWallClock":                60,
		"FesCoreMediaFlagRomLoadOnlyMask":       1,
		"FesCoreMediaFlagHotSwapMask":           2,
		"FesCoreMediaFlagWritableMask":          4,
	} {
		got, ok := abi.Constant(name)
		if !ok || got != want {
			t.Errorf("%s = %d (%v), want %d", name, got, ok, want)
		}
	}
	wantIfaces := []struct {
		id  string
		bit uint8
	}{
		{"fes.video.scanout", 0},
		{"fes.video.overlay", 1},
		{"fes.video.blitter", 2},
		{"fes.memory.hps-ddr", 3},
		{"fes.audio.pcm-s16-stereo-48k", 8},
		{"fes.audio.host-pcm", 9},
		{"fes.input.gamepad", 12},
		{"fes.input.keypad", 13},
		{"fes.input.keyboard", 14},
		{"fes.input.pointer", 15},
		{"fes.storage.rom-load", 16},
		{"fes.storage.removable", 17},
		{"fes.storage.block", 18},
		{"fes.persist.state", 19},
		{"fes.rtc.wall-clock", 20},
	}
	if len(abi.Interfaces) != len(wantIfaces) {
		t.Fatalf("len(interfaces) = %d, want %d", len(abi.Interfaces), len(wantIfaces))
	}
	for i, w := range wantIfaces {
		got := abi.Interfaces[i]
		if got.ID != w.id || got.Major != 1 || got.Minor != 0 || got.CapabilityBit != w.bit {
			t.Errorf("interfaces[%d] = %+v, want %+v (1.0)", i, got, w)
		}
	}
}

type coreV2Unit struct {
	present     bool
	min, max    uint32
	romLoadOnly bool
	hotSwap     bool
	writable    bool
	state       uint16
	epoch       uint16
	data        []byte

	beginWords    []uint16
	chunkWords    []uint16
	active        bool
	total         uint32
	expectedCRC   uint32
	received      uint32
	crc           uint32
	chunkLen      uint32
	chunkReceived uint32
	ordinal       uint32
}

type coreV2Model struct {
	caps      uint64
	build     [16]byte
	toggle    bool
	execReset bool

	video [8]uint16

	gamepad [4]uint16
	keypad  [4]uint16
	keyRows [9]uint16
	keyMode uint16

	units [8]coreV2Unit
}

func newCoreV2Model(caps uint64, buildHex string, video [8]uint16, units [8]coreV2Unit) *coreV2Model {
	raw, err := hex.DecodeString(buildHex)
	if err != nil || len(raw) != 16 {
		panic("invalid build hex")
	}
	m := &coreV2Model{
		caps:      caps,
		execReset: true,
		video:     video,
		keyMode:   3, // both HID rows and event queue
		units:     units,
	}
	copy(m.build[:], raw)
	for i := range m.units {
		if m.units[i].present {
			m.units[i].state = 1 // Empty
			m.units[i].data = make([]byte, 0)
		}
	}
	return m
}

func (m *coreV2Model) has(bit uint) bool {
	return m.caps&(uint64(1)<<bit) != 0
}

func (m *coreV2Model) cancelTransfers() {
	for i := range m.units {
		u := &m.units[i]
		u.beginWords = nil
		u.chunkWords = nil
		u.active = false
		u.chunkLen = 0
		u.chunkReceived = 0
		u.ordinal = 0
		if u.present && u.state == 2 {
			u.state = 1
		}
	}
}

func (m *coreV2Model) step(op, index, arg uint32) (uint32, uint32, [2]uint32, uint32) {
	m.toggle = !m.toggle
	fields := (op << 24) | (index << 16) | (arg & 0xffff)
	gpo0 := fields
	if !m.toggle {
		gpo0 |= 0x80000000
	}
	gpo1 := fields
	if m.toggle {
		gpo1 |= 0x80000000
	}

	errCode, data := m.exec(op, index, arg)
	gpi := uint32(0xf5000000)
	if m.toggle {
		gpi |= 0x00800000
	}
	if errCode != 0 {
		gpi |= 0x00400000 | errCode
		data = errCode
	} else {
		gpi |= data
	}
	return errCode, data, [2]uint32{gpo0, gpo1}, gpi
}

func (m *coreV2Model) exec(op, index, arg uint32) (uint32, uint32) {
	switch op {
	case 1: // Identity
		if arg != 0 {
			return 3, 0
		}
		if index >= 20 {
			return 2, 0
		}
		switch {
		case index == 0:
			return 0, 0x4546
		case index == 1:
			return 0, 0x3153
		case index == 2:
			return 0, 1
		case index == 3:
			return 0, 0
		case index == 4:
			return 0, 6
		case index == 5:
			return 0, 2
		case index == 6:
			return 0, 0
		case index == 7:
			return 0, 4
		case index >= 8 && index < 16:
			off := (index - 8) * 2
			return 0, uint32(m.build[off]) | uint32(m.build[off+1])<<8
		default:
			w := index - 16
			return 0, uint32((m.caps >> (16 * w)) & 0xffff)
		}
	case 2: // Execution
		if index != 0 {
			return 2, 0
		}
		if arg > 1 {
			return 3, 0
		}
		if arg == 0 {
			m.execReset = true
			m.gamepad = [4]uint16{}
			m.keypad = [4]uint16{}
			m.keyRows = [9]uint16{}
			m.cancelTransfers()
		} else {
			m.execReset = false
		}
		return 0, 0
	case 3: // VideoInfo
		if arg != 0 {
			return 3, 0
		}
		if index >= 8 {
			return 2, 0
		}
		return 0, uint32(m.video[index])
	case 4: // GamepadButtons
		if !m.has(12) {
			return 1, 0
		}
		if index >= 4 {
			return 2, 0
		}
		m.gamepad[index] = uint16(arg)
		return 0, 0
	case 6: // KeypadState
		if !m.has(13) {
			return 1, 0
		}
		if index >= 4 {
			return 2, 0
		}
		m.keypad[index] = uint16(arg)
		return 0, 0
	case 7: // KeyboardHid
		if !m.has(14) {
			return 1, 0
		}
		if index > 8 {
			return 2, 0
		}
		if (index == 0 && arg&0x000f != 0) || (index == 8 && arg&0xff00 != 0) {
			return 3, 0
		}
		m.keyRows[index] = uint16(arg)
		return 0, 0
	case 8: // KeyboardEvent
		if !m.has(14) {
			return 1, 0
		}
		if index < 4 || index > 0xe7 {
			return 2, 0
		}
		if arg > 1 {
			return 3, 0
		}
		return 0, 0x8000 // accepted
	case 9: // KeyboardStatus
		if !m.has(14) {
			return 1, 0
		}
		if arg != 0 {
			return 3, 0
		}
		if index == 0 {
			return 0, 0
		}
		if index == 1 {
			return 0, uint32(m.keyMode)
		}
		return 2, 0
	case 10: // PointerRelative
		if !m.has(15) {
			return 1, 0
		}
		port := index >> 4
		buttons := index & 0xf
		if port >= 2 || (index&0xc0) != 0 {
			return 2, 0
		}
		_ = buttons
		return 0, 0
	case 32: // MediaInfo
		if !m.has(16) && !m.has(17) {
			return 1, 0
		}
		if arg != 0 {
			return 3, 0
		}
		unit := index / 8
		field := index % 8
		if unit >= 8 {
			return 2, 0
		}
		u := &m.units[unit]
		if !u.present {
			if field == 5 {
				return 0, 0 // Absent
			}
			return 0, 0
		}
		flags := uint32(0)
		if u.romLoadOnly {
			flags |= 1
		}
		if u.hotSwap {
			flags |= 2
		}
		if u.writable {
			flags |= 4
		}
		vals := [8]uint32{u.min & 0xffff, u.min >> 16, u.max & 0xffff, u.max >> 16, 512, uint32(u.state), flags, uint32(u.epoch)}
		return 0, vals[field]
	case 33: // MediaBegin
		if !m.has(16) && !m.has(17) {
			return 1, 0
		}
		unit := index / 4
		word := index % 4
		if unit >= 8 || !m.units[unit].present {
			return 2, 0
		}
		u := &m.units[unit]
		if u.romLoadOnly && !m.execReset {
			return 4, 0
		}
		if word != uint32(len(u.beginWords)) {
			return 2, 0
		}
		u.beginWords = append(u.beginWords, uint16(arg))
		if len(u.beginWords) == 4 {
			total := uint32(u.beginWords[0]) | uint32(u.beginWords[1])<<16
			expectedCRC := uint32(u.beginWords[2]) | uint32(u.beginWords[3])<<16
			u.beginWords = nil
			if total < u.min || total > u.max {
				return 3, 0
			}
			u.active = true
			u.state = 2 // Loading
			u.total = total
			u.expectedCRC = expectedCRC
			u.received = 0
			u.crc = 0xffffffff
			u.chunkWords = nil
			u.chunkLen = 0
			u.chunkReceived = 0
			u.ordinal = 0
			u.data = make([]byte, 0, total)
		}
		return 0, 0
	case 34: // MediaChunk
		if !m.has(16) && !m.has(17) {
			return 1, 0
		}
		unit := index / 4
		word := index % 4
		if unit >= 8 || !m.units[unit].present {
			return 2, 0
		}
		u := &m.units[unit]
		if u.romLoadOnly && !m.execReset {
			return 4, 0
		}
		if !u.active || u.chunkLen != 0 {
			return 4, 0
		}
		if word != uint32(len(u.chunkWords)) {
			return 2, 0
		}
		u.chunkWords = append(u.chunkWords, uint16(arg))
		if len(u.chunkWords) == 3 {
			offset := uint32(u.chunkWords[0]) | uint32(u.chunkWords[1])<<16
			length := uint32(u.chunkWords[2])
			u.chunkWords = nil
			if offset != u.received || length == 0 || length > 512 || offset+length > u.total {
				return 3, 0
			}
			u.chunkLen = length
			u.chunkReceived = 0
			u.ordinal = 0
		}
		return 0, 0
	case 35: // MediaData
		if !m.has(16) && !m.has(17) {
			return 1, 0
		}
		var u *coreV2Unit
		for i := range m.units {
			if m.units[i].active && m.units[i].chunkLen != 0 {
				u = &m.units[i]
				break
			}
		}
		if u == nil {
			return 4, 0
		}
		if u.romLoadOnly && !m.execReset {
			return 4, 0
		}
		if index != u.ordinal {
			return 2, 0
		}
		rem := u.chunkLen - u.chunkReceived
		if rem == 1 && (arg&0xff00) != 0 {
			return 3, 0
		}
		lo := byte(arg & 0xff)
		u.data = append(u.data, lo)
		u.crc = coreV2CRCByte(u.crc, lo)
		u.received++
		u.chunkReceived++
		if rem > 1 {
			hi := byte((arg >> 8) & 0xff)
			u.data = append(u.data, hi)
			u.crc = coreV2CRCByte(u.crc, hi)
			u.received++
			u.chunkReceived++
		}
		u.ordinal++
		if u.chunkReceived == u.chunkLen {
			u.chunkLen = 0
			u.chunkReceived = 0
			u.ordinal = 0
		}
		return 0, 0
	case 36: // MediaCommit
		if !m.has(16) && !m.has(17) {
			return 1, 0
		}
		if arg != 0 {
			return 3, 0
		}
		if index >= 8 || !m.units[index].present {
			return 2, 0
		}
		u := &m.units[index]
		if u.romLoadOnly && !m.execReset {
			return 4, 0
		}
		if !u.active || u.chunkLen != 0 || u.received != u.total {
			return 4, 0
		}
		gotCRC := u.crc ^ 0xffffffff
		if gotCRC != u.expectedCRC {
			u.active = false
			u.state = 1
			return 3, 0
		}
		u.active = false
		u.state = 3 // Ready
		u.epoch++
		return 0, 0
	case 37: // MediaEject
		if !m.has(16) && !m.has(17) {
			return 1, 0
		}
		if arg != 0 {
			return 3, 0
		}
		if index >= 8 || !m.units[index].present {
			return 2, 0
		}
		u := &m.units[index]
		if u.romLoadOnly && !m.execReset {
			return 4, 0
		}
		u.active = false
		u.beginWords = nil
		u.chunkWords = nil
		u.chunkLen = 0
		u.state = 1
		u.data = nil
		u.epoch++
		return 0, 0
	default:
		return 1, 0
	}
}

func coreV2CRCByte(crc uint32, b byte) uint32 {
	c := crc ^ uint32(b)
	for i := 0; i < 8; i++ {
		if c&1 != 0 {
			c = (c >> 1) ^ 0xedb88320
		} else {
			c >>= 1
		}
	}
	return c
}

type coreV2Exchange struct {
	Name     string    `json:"name"`
	Opcode   uint32    `json:"opcode"`
	Index    uint32    `json:"index"`
	Argument uint32    `json:"argument"`
	GPO      [2]uint32 `json:"gpo"`
	GPI      uint32    `json:"gpi"`
	Error    uint32    `json:"error"`
	Data     uint32    `json:"data"`
}

type coreV2Scenario struct {
	Name         string           `json:"name"`
	Capabilities string           `json:"capabilities"`
	Exchanges    []coreV2Exchange `json:"exchanges"`
}

type coreV2Fixture struct {
	BuildID   string           `json:"build_id"`
	Scenarios []coreV2Scenario `json:"scenarios"`
}

func buildCoreV2Fixture() coreV2Fixture {
	const buildID = "0123456789abcdef0011223344556677"

	// Scenario 0: multi-media cartridge (unit 0, rom-load) + disk (unit 1, removable)
	var units0 [8]coreV2Unit
	units0[0] = coreV2Unit{present: true, min: 4, max: 64, romLoadOnly: true}
	units0[1] = coreV2Unit{present: true, min: 4, max: 64, hotSwap: true, writable: true}
	caps0 := uint64(1)<<0 | uint64(1)<<8 | uint64(1)<<12 | uint64(1)<<13 | uint64(1)<<14 | uint64(1)<<15 | uint64(1)<<16 | uint64(1)<<17
	video0 := [8]uint16{320, 240, 4, 3, 0, 60000, 0, 1}
	m0 := newCoreV2Model(caps0, buildID, video0, units0)

	var ex0 []coreV2Exchange
	add0 := func(name string, op, idx, arg uint32) {
		ec, data, gpo, gpi := m0.step(op, idx, arg)
		ex0 = append(ex0, coreV2Exchange{Name: name, Opcode: op, Index: idx, Argument: arg, GPO: gpo, GPI: gpi, Error: ec, Data: data})
	}
	for i := uint32(0); i < 20; i++ {
		add0(fmt.Sprintf("id-%d", i), 1, i, 0)
	}
	add0("id-oob", 1, 20, 0)
	for i := uint32(0); i < 8; i++ {
		add0(fmt.Sprintf("video-%d", i), 3, i, 0)
	}
	add0("gamepad-p0", 4, 0, 0x0190)
	add0("gamepad-p3", 4, 3, 0x8001)
	add0("gamepad-oob", 4, 4, 0)
	add0("keypad-p0", 6, 0, 0x0042)
	add0("kbd-row0-bad", 7, 0, 0x0001)
	add0("kbd-row1", 7, 1, 0x0010)
	add0("kbd-event-press", 8, 4, 1)
	add0("kbd-status-mode", 9, 1, 0)
	add0("pointer-rel", 10, 0x11, 0xfe02)

	// Load cartridge on unit 0 while held
	cart := []byte{'C', 'A', 'R', 'T', '1', '2'}
	cartCRC := crc32.ChecksumIEEE(cart)
	add0("u0-info-state", 32, 5, 0)
	add0("u0-info-flags", 32, 6, 0)
	add0("u0-begin-0", 33, 0, uint32(len(cart)))
	add0("u0-begin-1", 33, 1, 0)
	add0("u0-begin-2", 33, 2, cartCRC&0xffff)
	add0("u0-begin-3", 33, 3, cartCRC>>16)
	add0("u0-chunk-0", 34, 0, 0)
	add0("u0-chunk-1", 34, 1, 0)
	add0("u0-chunk-2", 34, 2, uint32(len(cart)))
	for i := 0; i < len(cart); i += 2 {
		add0(fmt.Sprintf("u0-data-%d", i/2), 35, uint32(i/2), uint32(cart[i])|uint32(cart[i+1])<<8)
	}
	add0("u0-commit", 36, 0, 0)
	add0("u0-ready", 32, 5, 0)

	// Release execution
	add0("exec-release", 2, 0, 1)

	// Cartridge unit 0 must reject hot-swap while running
	add0("u0-eject-running-reject", 37, 0, 0)

	// Removable disk on unit 1 hot-swaps while running
	disk := []byte{'D', 'I', 'S', 'K', 'A'}
	diskCRC := crc32.ChecksumIEEE(disk)
	add0("u1-info-flags", 32, 8+6, 0)
	add0("u1-begin-0", 33, 4+0, uint32(len(disk)))
	add0("u1-begin-1", 33, 4+1, 0)
	add0("u1-begin-2", 33, 4+2, diskCRC&0xffff)
	add0("u1-begin-3", 33, 4+3, diskCRC>>16)
	add0("u1-chunk-0", 34, 4+0, 0)
	add0("u1-chunk-1", 34, 4+1, 0)
	add0("u1-chunk-2", 34, 4+2, uint32(len(disk)))
	add0("u1-data-0", 35, 0, uint32(disk[0])|uint32(disk[1])<<8)
	add0("u1-data-1", 35, 1, uint32(disk[2])|uint32(disk[3])<<8)
	add0("u1-data-2", 35, 2, uint32(disk[4]))
	add0("u1-commit", 36, 1, 0)
	add0("u1-ready", 32, 8+5, 0)
	add0("u1-eject", 37, 1, 0)
	add0("u1-empty", 32, 8+5, 0)

	// Hold execution and eject cartridge unit 0
	add0("exec-hold", 2, 0, 0)
	add0("u0-eject-held", 37, 0, 0)
	add0("u0-empty", 32, 5, 0)

	// Scenario 1: minimal menu-mode core (no inputs/storage)
	var units1 [8]coreV2Unit
	caps1 := uint64(1)<<0 | uint64(1)<<1 | uint64(1)<<2 | uint64(1)<<8 | uint64(1)<<9
	video1 := [8]uint16{1280, 720, 16, 9, 0, 60000, 0, 1}
	m1 := newCoreV2Model(caps1, buildID, video1, units1)
	var ex1 []coreV2Exchange
	add1 := func(name string, op, idx, arg uint32) {
		ec, data, gpo, gpi := m1.step(op, idx, arg)
		ex1 = append(ex1, coreV2Exchange{Name: name, Opcode: op, Index: idx, Argument: arg, GPO: gpo, GPI: gpi, Error: ec, Data: data})
	}
	for i := uint32(0); i < 20; i++ {
		add1(fmt.Sprintf("id-%d", i), 1, i, 0)
	}
	add1("video-w", 3, 0, 0)
	add1("video-h", 3, 1, 0)
	add1("gamepad-absent", 4, 0, 0)
	add1("keyboard-absent", 7, 1, 0)
	add1("media-absent", 32, 5, 0)

	return coreV2Fixture{
		BuildID: buildID,
		Scenarios: []coreV2Scenario{
			{Name: "cartridge-plus-removable", Capabilities: fmt.Sprintf("0x%x", caps0), Exchanges: ex0},
			{Name: "menu-minimal", Capabilities: fmt.Sprintf("0x%x", caps1), Exchanges: ex1},
		},
	}
}

func TestFesCoreV2GoldenExchanges(t *testing.T) {
	want := buildCoreV2Fixture()
	encoded, err := json.MarshalIndent(want, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	encoded = append(encoded, '\n')
	path := filepath.Join(repoRoot(t), "testdata", "fes-core-v2", "exchanges.json")
	if os.Getenv("FES_UPDATE_FIXTURES") == "1" {
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, encoded, 0644); err != nil {
			t.Fatal(err)
		}
		return
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(encoded) {
		t.Fatalf("fes-core-v2 fixture drift in %s; regenerate with FES_UPDATE_FIXTURES=1", path)
	}
}
