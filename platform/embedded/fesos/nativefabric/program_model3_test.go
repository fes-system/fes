// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	cg "github.com/fes-system/fes/platform/de25runtime/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/fat"
	"github.com/fes-system/fes/platform/de25runtime/hpswindow"
	"github.com/fes-system/fes/platform/de25runtime/model3loader"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/model3"
	"github.com/fes-system/fes/sources/software/protocol"
)

type model3MockHW struct {
	mu           sync.Mutex
	addr         uint32
	bridgeStatus uint32
	status       uint32
	cfg          uint32
	secKey       uint32
	dropCfgMask  uint32
	dropSecKey   bool
	clearStatus  uint32
	regs         map[uint32]uint32
	bank         map[uint32]uint32
	eeprom              [cg.FesDe25Model3LoaderEepromWords]uint16
	isHeld              func() bool
	eepromReadWhileHeld bool
}

func newModel3MockHW() *model3MockHW {
	return &model3MockHW{
		bridgeStatus: cg.FesDe25Model3LoaderBridgeStatusMemoryReady | cg.FesDe25Model3LoaderBridgeStatusExecHold,
		status:       cg.FesDe25Model3LoaderStatusMemoryReady,
		regs:         map[uint32]uint32{},
		bank:         map[uint32]uint32{},
	}
}

func (m *model3MockHW) Read32(off uint32) (uint32, error) {
	switch off {
	case cg.FesDe25Model3LoaderBridgeIdOffset:
		return cg.FesDe25Model3LoaderBridgeId, nil
	case cg.FesDe25Model3LoaderBridgeStatusOffset:
		if m.isHeld != nil && !m.isHeld() {
			m.bridgeStatus &^= cg.FesDe25Model3LoaderBridgeStatusExecHold
		}
		return m.bridgeStatus, nil
	case cg.FesDe25Model3LoaderDataNoincOffset, cg.FesDe25Model3LoaderDataOffset:
		if m.addr&cg.FesDe25Model3LoaderRegPageBit != 0 {
			reg := m.addr & ^cg.FesDe25Model3LoaderRegPageBit
			switch reg {
			case cg.FesDe25Model3LoaderIdOffset:
				return cg.FesDe25Model3LoaderId, nil
			case cg.FesDe25Model3LoaderStatusOffset:
				if m.isHeld != nil && m.isHeld() {
					return m.status &^ cg.FesDe25Model3LoaderStatusRunning, nil
				}
				return m.status, nil
			case cg.FesDe25Model3LoaderCfgOffset:
				return m.cfg, nil
			case cg.FesDe25Model3LoaderSecKeyOffset:
				return m.secKey, nil
			case cg.FesDe25Model3LoaderClearStatusOffset:
				return m.clearStatus, nil
			case cg.FesDe25Model3LoaderEepDataOffset:
				if m.isHeld != nil && m.isHeld() {
					m.eepromReadWhileHeld = true
					return 0, nil
				}
				idx := m.regs[cg.FesDe25Model3LoaderEepCtrlOffset] & 0x3F
				return uint32(m.eeprom[idx]), nil
			default:
				return m.regs[reg], nil
			}
		}
		v := m.bank[m.addr]
		if off == cg.FesDe25Model3LoaderDataOffset {
			m.addr += 4
		}
		return v, nil
	default:
		return 0, nil
	}
}

func (m *model3MockHW) Write32(off, val uint32) error {
	switch off {
	case cg.FesDe25Model3LoaderAddrOffset:
		m.addr = val
	case cg.FesDe25Model3LoaderDataNoincOffset, cg.FesDe25Model3LoaderDataOffset:
		if m.addr&cg.FesDe25Model3LoaderRegPageBit != 0 {
			reg := m.addr & ^cg.FesDe25Model3LoaderRegPageBit
			switch reg {
			case cg.FesDe25Model3LoaderCmdOffset:
				switch val {
				case cg.FesDe25Model3LoaderCmdStop:
					m.status &^= cg.FesDe25Model3LoaderStatusRunning
				case cg.FesDe25Model3LoaderCmdRun:
					m.status |= cg.FesDe25Model3LoaderStatusRunning
				case cg.FesDe25Model3LoaderCmdClr:
					for k := range m.bank {
						if k < cg.FesDe25Model3LoaderBackupRamOffset || k >= cg.FesDe25Model3LoaderBackupRamOffset+cg.FesDe25Model3LoaderBackupRamBytes {
							delete(m.bank, k)
						}
					}
					m.clearStatus = cg.FesDe25Model3LoaderClearStatusDone
				}
			case cg.FesDe25Model3LoaderCfgOffset:
				m.cfg = val &^ m.dropCfgMask
			case cg.FesDe25Model3LoaderSecKeyOffset:
				if m.dropSecKey {
					m.secKey = 0
				} else {
					m.secKey = val
				}
			case cg.FesDe25Model3LoaderEepCtrlOffset:
				if val&0x80000000 != 0 {
					m.eeprom[val&0x3F] = uint16(m.regs[cg.FesDe25Model3LoaderEepDataOffset] & 0xFFFF)
				} else {
					m.regs[reg] = val
				}
			default:
				m.regs[reg] = val
			}
			return nil
		}
		m.bank[m.addr] = val
		if off == cg.FesDe25Model3LoaderDataOffset {
			m.addr += 4
		}
	}
	return nil
}

type model3TestCPU struct {
	*batchedStandardCPU
	hw *model3MockHW
}

func (c *model3TestCPU) WithModel3Batch(_ uint64, use func(computer.IO) error) error {
	c.hw.mu.Lock()
	defer c.hw.mu.Unlock()
	return use(c.hw)
}

func buildTestModel3Stream(t *testing.T) ([]byte, string, []byte) {
	t.Helper()
	payload := make([]byte, 4096)
	for i := range payload {
		payload[i] = byte(i*11 + 5)
	}
	hdr := model3.Header{
		Version:   model3.Version,
		InputMode: model3.InputModeVF3,
		Stepping:  model3.Stepping10,
		InitSysP1: model3.VF3InitSysP1,
		InitSysB1: model3.DefaultSysB1,
		InitAdcLo: model3.DefaultAdcLo,
		InitAdcHi: model3.DefaultAdcHi,
		Regions: []model3.Region{
			{BankBOffset: model3.BankBSoundSamplesOffset, ByteLen: uint32(len(payload)), MirrorOffset: model3.BankBSoundSamplesMirror},
		},
	}
	hb, err := model3.EncodeHeader(hdr)
	if err != nil {
		t.Fatal(err)
	}
	img := append(hb, payload...)
	sum := sha256.Sum256(img)
	return img, hex.EncodeToString(sum[:]), payload
}

func TestModel3AdmissionLoadInputAndPersistence(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	loader, err = loader.WithDE25StandardScanout()
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = loader
	r.f.s.state.loader = loader

	store, lfs := newLibraryTestStore(t, r, fstest.MapFS{})
	if err := store.SetLibraryDataRoots(packagestore.FESData3CoreDataRoot, packagestore.FESData3MediaDataRoot, packagestore.FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}
	r.f.s.state.store = store

	m3Spec := runtimeadmission.DE25StandardCore{
		ID: protocol.Model3Core,
		Interfaces: []runtimeadmission.DE25StandardInterface{
			{ID: cg.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
			{ID: runtimeadmission.DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
			{ID: runtimeadmission.DE25Model3LoaderInterfaceID, Major: 1, Minor: 0, Required: true},
		},
		ABIMinor:  0,
		Gamepad:   true,
		HPSWindow: true,
	}
	req, files, _, _ := standardPackageFixture(t, loader, m3Spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	m3Pkg := files[req.Path]

	pcxtSpec, _ := runtimeadmission.FindDE25StandardCore("fes.pcxt-dos")
	pcxtReq, pcxtFiles, _, _ := standardPackageFixture(t, loader, pcxtSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	pcxtIn := pcxtFiles[pcxtReq.Path]
	if len(pcxtReq.Sources) > 0 {
		pcxtIn, err = corepackage.WriteROMInput(corepackage.ROMInput{Package: pcxtIn, ROM: pcxtFiles[pcxtReq.Sources[0].Path]})
		if err != nil {
			t.Fatal(err)
		}
	}

	caps := uint32(cg.FesComputerCapabilityVideoFixed720p60 |
		cg.FesComputerCapabilityKeyboardHid |
		cg.FesComputerCapabilityGamepadPorts |
		cg.FesComputerCapabilityAudioPcmS16Stereo48k |
		cg.FesComputerCapabilityVideoSessionDisplay |
		cg.FesComputerCapabilityMemoryHpsDdr)
	m3Port := newStandardMockPort(r.f.cpu.computerCPU, 0, caps, "0123456789abcdef0123456789abcdef", 0)
	r.f.cpu.port = m3Port
	hw := newModel3MockHW()
	r.f.loader.boot.cpu = &model3TestCPU{
		batchedStandardCPU: &batchedStandardCPU{reloadCPU: r.f.cpu, port: m3Port},
		hw:                 hw,
	}
	// Release exec_hold once the mock core starts running.
	hw.isHeld = func() bool { return m3Port.held }

	winMem := &fakeWindowMem{buf: make([]byte, cg.FesDe25HpsWindowSpan)}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := r.f.s.SetHPSWindowOpener(func(ctx context.Context, gen, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
			Base: 0x2000_0000, Span: uint64(len(winMem.buf)), Generation: gen,
		})
	}); err != nil {
		t.Fatal(err)
	}

	_, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := controllableProgramTarget{
		programTarget: programTarget{r.f.s, r.f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}

	img, imgSHA, payload := buildTestModel3Stream(t)

	// 1. Reject Model3Image on non-model3 core.
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(pcxtIn)), bytes.NewReader(pcxtIn), pcxtReq.PackageID, protocol.LibraryMachineBinding{
		GameID:      "vf3",
		Model3Image: imgSHA,
	}); apiErr == nil || apiErr.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("expected CodeUnsupportedOperation on non-model3 core, got %+v", apiErr)
	}

	// 2. Reject Model 3 core without image.
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
		GameID: "vf3",
	}); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("expected CodeBadRequest without Model3Image, got %+v", apiErr)
	}

	// 3. Reject missing staged image.
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "vf3",
		Model3Image: imgSHA,
	}); apiErr == nil || apiErr.Code != protocol.CodeBadRequest || apiErr.Phase != "admission" {
		t.Fatalf("expected admission error for missing staged image, got %+v", apiErr)
	}

	// 4. Reject corrupt staged image and remove it.
	if _, err := store.StageDiskImage(ctx, imgSHA, int64(len(img)), bytes.NewReader(img)); err != nil {
		t.Fatal(err)
	}
	lfs.MapFS[store.DiskImagePath(imgSHA)].Data[model3.HeaderSize+4] ^= 0xFF
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "vf3",
		Model3Image: imgSHA,
	}); apiErr == nil || apiErr.Code != protocol.CodeDigestMismatch {
		t.Fatalf("expected CodeDigestMismatch for corrupt Model 3 image, got %+v", apiErr)
	}
	if probe, _ := store.ProbeDiskImage(ctx, imgSHA); probe.Staged {
		t.Fatal("expected corrupt Model 3 image removed")
	}

	// 5. Reject bad FESM3R1 header.
	badImg := make([]byte, model3.HeaderSize+512)
	copy(badImg, "BADMAGIC")
	badSum := sha256.Sum256(badImg)
	badSHA := hex.EncodeToString(badSum[:])
	if _, err := store.StageDiskImage(ctx, badSHA, int64(len(badImg)), bytes.NewReader(badImg)); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "vf3",
		Model3Image: badSHA,
	}); apiErr == nil || apiErr.Code != protocol.CodeBadRequest || !strings.Contains(apiErr.Message, "magic") {
		t.Fatalf("expected bad header rejection, got %+v", apiErr)
	}

	// 5b. Reject genuinely invalid stepping/input-mode headers at admission.
	for _, tc := range []struct {
		name string
		off  int
		val  uint32
	}{
		{"invalid-stepping", 36, 99},
		{"invalid-input-mode", 12, cg.FesDe25Model3LoaderInputModeAnalogJoystick + 1},
	} {
		unsupImg := append([]byte(nil), img...)
		binary.LittleEndian.PutUint32(unsupImg[tc.off:tc.off+4], tc.val)
		unsupSum := sha256.Sum256(unsupImg)
		unsupSHA := hex.EncodeToString(unsupSum[:])
		if _, err := store.StageDiskImage(ctx, unsupSHA, int64(len(unsupImg)), bytes.NewReader(unsupImg)); err != nil {
			t.Fatalf("%s StageDiskImage: %v", tc.name, err)
		}
		if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
			GameID:      tc.name,
			Model3Image: unsupSHA,
		}); apiErr == nil || apiErr.Code != protocol.CodeBadRequest || apiErr.Phase != "admission" {
			t.Fatalf("%s expected CodeBadRequest/admission rejection, got %+v", tc.name, apiErr)
		}
	}

	// 5c. Accept and load Step 2.1 + 315-5881 + 64 MiB VROM + Ski + DSB2 32 MiB.
	fullHdr := model3.Header{
		Version: model3.Version, InputMode: model3.InputModeSki, Stepping: model3.Stepping21, EncryptionKey: 0x29222AC8,
		InitSysP1: model3.StdStep2InitSysP1, InitSysB1: model3.DefaultSysB1, InitAdcLo: model3.DefaultAdcLo, InitAdcHi: model3.DefaultAdcHi,
		Regions: []model3.Region{
			{BankBOffset: model3.BankBVromHiOffset, ByteLen: uint32(len(payload))},
			{BankBOffset: model3.BankBDsb2MpegOffset + 0x01000000, ByteLen: uint32(len(payload))},
		},
	}
	fullHB, err := model3.EncodeHeader(fullHdr)
	if err != nil {
		t.Fatalf("fullHdr EncodeHeader: %v", err)
	}
	fullPayload := append(append([]byte(nil), payload...), payload...)
	fullImg := append(fullHB, fullPayload...)
	fullSum := sha256.Sum256(fullImg)
	fullSHA := hex.EncodeToString(fullSum[:])
	if _, err := store.StageDiskImage(ctx, fullSHA, int64(len(fullImg)), bytes.NewReader(fullImg)); err != nil {
		t.Fatalf("fullImg StageDiskImage: %v", err)
	}
	hw.mu.Lock()
	hw.bank[cg.FesDe25Model3LoaderSecurityRamOffset] = 0xDEADBEEF
	hw.bridgeStatus |= cg.FesDe25Model3LoaderBridgeStatusExecHold
	hw.mu.Unlock()
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "skichamp",
		Model3Image: fullSHA,
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(step21-full): %+v", apiErr)
	}
	wantFullCfg := cg.FesDe25Model3LoaderCfgStep21 | cg.FesDe25Model3LoaderCfgVrom64 | cg.FesDe25Model3LoaderCfgSki | cg.FesDe25Model3LoaderCfgDsb2 | cg.FesDe25Model3LoaderCfgDsb232m
	if hw.cfg != wantFullCfg || hw.secKey != fullHdr.EncryptionKey || hw.bank[cg.FesDe25Model3LoaderSecurityRamOffset] != 0 {
		t.Fatalf("step21-full state mismatch: cfg=%#x secKey=%#x secRam0=%#x", hw.cfg, hw.secKey, hw.bank[cg.FesDe25Model3LoaderSecurityRamOffset])
	}
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}
	hw.mu.Lock()
	hw.bridgeStatus |= cg.FesDe25Model3LoaderBridgeStatusExecHold
	hw.mu.Unlock()

	// 6. Stage valid image, launch, verify region+mirror loaded, route P1/P2 input, save on Stop.
	if _, err := store.StageDiskImage(ctx, imgSHA, int64(len(img)), bytes.NewReader(img)); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "vf3",
		Model3Image: imgSHA,
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(model3): %+v", apiErr)
	}
	if got := hw.bank[model3.BankBSoundSamplesMirror]; got != binary.LittleEndian.Uint32(payload[:4]) {
		t.Fatalf("mirror first word = %#x want %#x", got, binary.LittleEndian.Uint32(payload[:4]))
	}
	sess := ProgramSession{service: r.f.s.state, generation: r.f.s.Status().Generation}
	if !r.f.s.GamepadCapable(sess) {
		t.Fatal("expected Model 3 GamepadCapable == true")
	}
	if err := r.f.s.ControllerButtons(ctx, sess, 0, 0x10); err != nil {
		t.Fatalf("ControllerButtons P1: %v", err)
	}
	if err := r.f.s.ControllerButtons(ctx, sess, 1, model3loader.InputX); err != nil {
		t.Fatalf("ControllerButtons P2: %v", err)
	}
	if got := hw.regs[cg.FesDe25Model3LoaderInputSysP1Offset]; (got>>8)&0x01 != 0 || (got>>16)&0x04 != 0 {
		t.Fatalf("unexpected encoded InputSysP1=%#x", got)
	}

	// Mutate EEPROM & Backup RAM, then Stop to persist.
	hw.mu.Lock()
	hw.eeprom[5] = 0x55AA
	hw.bank[cg.FesDe25Model3LoaderBackupRamOffset] = 0x11223344
	hw.mu.Unlock()
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}
	if hw.eepromReadWhileHeld {
		t.Fatal("Model 3 EEPROM was read while execution reset was held")
	}
	persisted, err := store.LoadModel3Persistence(ctx, "vf3")
	if err != nil || persisted == nil || persisted.EEPROM[5] != 0x55AA || binary.LittleEndian.Uint32(persisted.BackupRAM[:4]) != 0x11223344 {
		t.Fatalf("persisted Model 3 state mismatch: err=%v ok=%v", err, persisted != nil)
	}

	// Relaunch and confirm Backup RAM + EEPROM are restored.
	hw.mu.Lock()
	hw.eeprom[5] = 0
	hw.bank[cg.FesDe25Model3LoaderBackupRamOffset] = 0
	hw.bridgeStatus |= cg.FesDe25Model3LoaderBridgeStatusExecHold
	hw.mu.Unlock()
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "vf3",
		Model3Image: imgSHA,
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(model3 relaunch): %+v", apiErr)
	}
	if hw.eeprom[5] != 0x55AA || hw.bank[cg.FesDe25Model3LoaderBackupRamOffset] != 0x11223344 {
		t.Fatalf("relaunch did not restore persistence: eep5=%#x bram0=%#x", hw.eeprom[5], hw.bank[cg.FesDe25Model3LoaderBackupRamOffset])
	}
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}
}

func TestModel3CoreCapabilityReadbackRejected(t *testing.T) {
	for _, tc := range []struct {
		name        string
		dropCfgMask uint32
		dropSecKey  bool
		want        string
	}{
		{"drop-step21", cg.FesDe25Model3LoaderCfgStep21, false, "Step 2.1"},
		{"drop-seckey", 0, true, "315-5881"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
			defer cancel()

			r, _ := mixedMenuTest(t)
			loader, err := r.f.loader.WithDE25StandardCores()
			if err != nil {
				t.Fatal(err)
			}
			loader, err = loader.WithDE25StandardScanout()
			if err != nil {
				t.Fatal(err)
			}
			r.f.loader = loader
			r.f.s.state.loader = loader

			store, _ := newLibraryTestStore(t, r, fstest.MapFS{})
			if err := store.SetLibraryDataRoots(packagestore.FESData3CoreDataRoot, packagestore.FESData3MediaDataRoot, packagestore.FESData3StagedDiskImagesRoot); err != nil {
				t.Fatal(err)
			}
			r.f.s.state.store = store

			m3Spec := runtimeadmission.DE25StandardCore{
				ID: protocol.Model3Core,
				Interfaces: []runtimeadmission.DE25StandardInterface{
					{ID: cg.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
					{ID: runtimeadmission.DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
					{ID: runtimeadmission.DE25Model3LoaderInterfaceID, Major: 1, Minor: 0, Required: true},
				},
				ABIMinor:  0,
				Gamepad:   true,
				HPSWindow: true,
			}
			req, files, _, _ := standardPackageFixture(t, loader, m3Spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
			m3Pkg := files[req.Path]

			caps := uint32(cg.FesComputerCapabilityVideoFixed720p60 |
				cg.FesComputerCapabilityKeyboardHid |
				cg.FesComputerCapabilityGamepadPorts |
				cg.FesComputerCapabilityAudioPcmS16Stereo48k |
				cg.FesComputerCapabilityVideoSessionDisplay |
				cg.FesComputerCapabilityMemoryHpsDdr)
			m3Port := newStandardMockPort(r.f.cpu.computerCPU, 0, caps, "0123456789abcdef0123456789abcdef", 0)
			r.f.cpu.port = m3Port
			hw := newModel3MockHW()
			hw.dropCfgMask = tc.dropCfgMask
			hw.dropSecKey = tc.dropSecKey
			hw.isHeld = func() bool { return m3Port.held }
			r.f.loader.boot.cpu = &model3TestCPU{
				batchedStandardCPU: &batchedStandardCPU{reloadCPU: r.f.cpu, port: m3Port},
				hw:                 hw,
			}

			winMem := &fakeWindowMem{buf: make([]byte, cg.FesDe25HpsWindowSpan)}
			winIO := &fakeWindowIO{regs: map[uint32]uint32{
				cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
				cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
				cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
			}}
			if err := r.f.s.SetHPSWindowOpener(func(ctx context.Context, gen, span uint64) (*hpswindow.Window, error) {
				return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
					Base: 0x2000_0000, Span: uint64(len(winMem.buf)), Generation: gen,
				})
			}); err != nil {
				t.Fatal(err)
			}

			_, controller := newProgramNetwork(t)
			if err := r.f.s.AttachNetwork(controller); err != nil {
				t.Fatal(err)
			}
			backend, err := NewProgramBackend(r.f.s, nil)
			if err != nil {
				t.Fatal(err)
			}
			target := controllableProgramTarget{
				programTarget: programTarget{r.f.s, r.f.s.Status().Owner, testProgramBootID},
				backend:       backend,
			}

			payload := make([]byte, 4096)
			hdr := model3.Header{
				Version: model3.Version, InputMode: model3.InputModeSki, Stepping: model3.Stepping21, EncryptionKey: 0x29222AC8,
				InitSysP1: model3.StdStep2InitSysP1, InitSysB1: model3.DefaultSysB1, InitAdcLo: model3.DefaultAdcLo, InitAdcHi: model3.DefaultAdcHi,
				Regions: []model3.Region{{BankBOffset: model3.BankBVromHiOffset, ByteLen: uint32(len(payload))}},
			}
			hb, err := model3.EncodeHeader(hdr)
			if err != nil {
				t.Fatal(err)
			}
			img := append(hb, payload...)
			sum := sha256.Sum256(img)
			imgSHA := hex.EncodeToString(sum[:])
			if _, err := store.StageDiskImage(ctx, imgSHA, int64(len(img)), bytes.NewReader(img)); err != nil {
				t.Fatal(err)
			}
			if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
				GameID:      tc.name,
				Model3Image: imgSHA,
			}); apiErr == nil || !strings.Contains(apiErr.Message, tc.want) {
				t.Fatalf("expected %q capability rejection, got %+v", tc.want, apiErr)
			}
		})
	}
}

type failSaveLibraryFS struct {
	*libraryTestFS
	failWrite error
}

func (f *failSaveLibraryFS) ReplaceFile(ctx context.Context, name string, data []byte) error {
	if f.failWrite != nil {
		return f.failWrite
	}
	return f.libraryTestFS.ReplaceFile(ctx, name, data)
}

func TestModel3StopRetainsPendingPersistenceAcrossNoSpace(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	loader, err = loader.WithDE25StandardScanout()
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = loader
	r.f.s.state.loader = loader

	fsWrap := &failSaveLibraryFS{
		libraryTestFS: &libraryTestFS{rwStandardFS: &rwStandardFS{MapFS: fstest.MapFS{}}},
	}
	sl := &sharedTestLease{r: r.f.lease.r}
	sl.r.Shared = true
	store, err := packagestore.New(fsWrap, sl)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.SetLibraryDataRoots(packagestore.FESData3CoreDataRoot, packagestore.FESData3MediaDataRoot, packagestore.FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}
	r.f.s.state.store = store

	m3Spec := runtimeadmission.DE25StandardCore{
		ID: protocol.Model3Core,
		Interfaces: []runtimeadmission.DE25StandardInterface{
			{ID: cg.FesComputerInterfaceMemoryHpsDdrID, Major: 1, Minor: 0, Required: true},
			{ID: runtimeadmission.DE25HPSWindowInterfaceID, Major: 1, Minor: 0, Required: true},
			{ID: runtimeadmission.DE25Model3LoaderInterfaceID, Major: 1, Minor: 0, Required: true},
		},
		ABIMinor:  0,
		Gamepad:   true,
		HPSWindow: true,
	}
	req, files, _, _ := standardPackageFixture(t, loader, m3Spec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	m3Pkg := files[req.Path]

	caps := uint32(cg.FesComputerCapabilityVideoFixed720p60 |
		cg.FesComputerCapabilityKeyboardHid |
		cg.FesComputerCapabilityGamepadPorts |
		cg.FesComputerCapabilityAudioPcmS16Stereo48k |
		cg.FesComputerCapabilityVideoSessionDisplay |
		cg.FesComputerCapabilityMemoryHpsDdr)
	m3Port := newStandardMockPort(r.f.cpu.computerCPU, 0, caps, "0123456789abcdef0123456789abcdef", 0)
	r.f.cpu.port = m3Port
	hw := newModel3MockHW()
	hw.isHeld = func() bool { return m3Port.held }
	r.f.loader.boot.cpu = &model3TestCPU{
		batchedStandardCPU: &batchedStandardCPU{reloadCPU: r.f.cpu, port: m3Port},
		hw:                 hw,
	}

	winMem := &fakeWindowMem{buf: make([]byte, cg.FesDe25HpsWindowSpan)}
	winIO := &fakeWindowIO{regs: map[uint32]uint32{
		cg.FesDe25HpsWindowIdOffset:      cg.FesDe25HpsWindowIdentity,
		cg.FesDe25HpsWindowVersionOffset: cg.FesDe25HpsWindowVersion,
		cg.FesDe25HpsWindowStatusOffset:  cg.FesDe25HpsWindowStatusHeld | cg.FesDe25HpsWindowStatusDrained,
	}}
	if err := r.f.s.SetHPSWindowOpener(func(ctx context.Context, gen, span uint64) (*hpswindow.Window, error) {
		return hpswindow.Open(winIO, winMem, hpswindow.GrantConfig{
			Base: 0x2000_0000, Span: uint64(len(winMem.buf)), Generation: gen,
		})
	}); err != nil {
		t.Fatal(err)
	}

	_, controller := newProgramNetwork(t)
	if err := r.f.s.AttachNetwork(controller); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(r.f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	target := controllableProgramTarget{
		programTarget: programTarget{r.f.s, r.f.s.Status().Owner, testProgramBootID},
		backend:       backend,
	}

	img, imgSHA, _ := buildTestModel3Stream(t)
	if _, err := store.StageDiskImage(ctx, imgSHA, int64(len(img)), bytes.NewReader(img)); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "vf3",
		Model3Image: imgSHA,
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(model3): %+v", apiErr)
	}

	hw.mu.Lock()
	hw.eeprom[7] = 0xCAFE
	hw.bank[cg.FesDe25Model3LoaderBackupRamOffset] = 0xDEADBEEF
	hw.mu.Unlock()
	fsWrap.failWrite = fat.ErrNoSpace

	stStop, stopErr := target.Stop(ctx)
	if stopErr == nil || stopErr.Code != protocol.CodeSaveFailed {
		t.Fatalf("Stop with ErrNoSpace = (%+v, %+v), want CodeSaveFailed", stStop, stopErr)
	}
	if cur := r.f.s.Status(); cur.State != ProgramReady {
		t.Fatalf("expected service to stay ProgramReady after recoverable Stop ErrNoSpace, got %s", cur.State)
	}
	if hw.eepromReadWhileHeld {
		t.Fatal("Model 3 EEPROM was read while execution reset was held")
	}

	// While storage cannot accept the retained Model 3 capture, launching must fail cleanly.
	if _, lErr := target.LoadLibraryMachineCore(ctx, int64(len(m3Pkg)), bytes.NewReader(m3Pkg), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "vf3",
		Model3Image: imgSHA,
	}); lErr == nil {
		t.Fatal("expected LoadLibraryMachineCore to refuse while Model 3 capture remains unflushed")
	}

	// Repair storage and retry Stop: retained Model 3 persistence flushes cleanly.
	fsWrap.failWrite = nil
	if stRetry, retryErr := target.Stop(ctx); retryErr != nil || stRetry.State != protocol.StateIdle {
		t.Fatalf("Stop retry after clearing ErrNoSpace = (%+v, %+v)", stRetry, retryErr)
	}
	if cur := r.f.s.Status(); cur.Error != "" {
		t.Fatalf("expected cleared service error after retry Stop, got %q", cur.Error)
	}
	persisted, err := store.LoadModel3Persistence(ctx, "vf3")
	if err != nil || persisted == nil || persisted.EEPROM[7] != 0xCAFE || binary.LittleEndian.Uint32(persisted.BackupRAM[:4]) != 0xDEADBEEF {
		t.Fatalf("persisted Model 3 state mismatch after retry: err=%v ok=%v", err, persisted != nil)
	}
}
