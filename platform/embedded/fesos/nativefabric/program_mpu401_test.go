// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"math"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/embedded/fesos/computer"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

func buildTestSF2(t *testing.T) ([]byte, string) {
	t.Helper()
	u16 := func(out *[]byte, v uint16) {
		var b [2]byte
		binary.LittleEndian.PutUint16(b[:], v)
		*out = append(*out, b[:]...)
	}
	u32 := func(out *[]byte, v uint32) {
		var b [4]byte
		binary.LittleEndian.PutUint32(b[:], v)
		*out = append(*out, b[:]...)
	}
	chunk := func(out *[]byte, id string, body []byte) {
		*out = append(*out, id...)
		u32(out, uint32(len(body)))
		*out = append(*out, body...)
		if len(body)&1 != 0 {
			*out = append(*out, 0)
		}
	}
	list := func(out *[]byte, id string, body []byte) {
		p := append([]byte(id), body...)
		chunk(out, "LIST", p)
	}
	name := func(out *[]byte, s string) {
		var b [20]byte
		copy(b[:], s)
		*out = append(*out, b[:]...)
	}

	const frames = 240
	var smpl []byte
	for i := 0; i < frames; i++ {
		u16(&smpl, uint16(int16(math.Sin(2*math.Pi*float64(i)/frames)*20000)))
	}
	for i := 0; i < 46; i++ {
		u16(&smpl, 0)
	}
	var sdta []byte
	chunk(&sdta, "smpl", smpl)

	var phdr []byte
	name(&phdr, "Lead")
	u16(&phdr, 0)
	u16(&phdr, 0)
	u16(&phdr, 0)
	u32(&phdr, 0)
	u32(&phdr, 0)
	u32(&phdr, 0)
	name(&phdr, "EOP")
	u16(&phdr, 0)
	u16(&phdr, 0)
	u16(&phdr, 1)
	u32(&phdr, 0)
	u32(&phdr, 0)
	u32(&phdr, 0)

	var pbag []byte
	u16(&pbag, 0)
	u16(&pbag, 0)
	u16(&pbag, 1)
	u16(&pbag, 0)
	pmod := make([]byte, 10)
	var pgen []byte
	u16(&pgen, 41)
	u16(&pgen, 0)
	u16(&pgen, 0)
	u16(&pgen, 0)

	var inst []byte
	name(&inst, "Inst")
	u16(&inst, 0)
	name(&inst, "EOI")
	u16(&inst, 1)

	var ibag []byte
	u16(&ibag, 0)
	u16(&ibag, 0)
	u16(&ibag, 2)
	u16(&ibag, 0)
	imod := make([]byte, 10)
	var igen []byte
	u16(&igen, 54)
	u16(&igen, 1)
	u16(&igen, 53)
	u16(&igen, 0)
	u16(&igen, 0)
	u16(&igen, 0)

	var shdr []byte
	name(&shdr, "Sine")
	u32(&shdr, 0)
	u32(&shdr, frames)
	u32(&shdr, 0)
	u32(&shdr, frames)
	u32(&shdr, 48000)
	shdr = append(shdr, 60, 0)
	u16(&shdr, 0)
	u16(&shdr, 1)
	name(&shdr, "EOS")
	shdr = append(shdr, make([]byte, 26)...)

	var pdta []byte
	chunk(&pdta, "phdr", phdr)
	chunk(&pdta, "pbag", pbag)
	chunk(&pdta, "pmod", pmod)
	chunk(&pdta, "pgen", pgen)
	chunk(&pdta, "inst", inst)
	chunk(&pdta, "ibag", ibag)
	chunk(&pdta, "imod", imod)
	chunk(&pdta, "igen", igen)
	chunk(&pdta, "shdr", shdr)

	sfbk := []byte("sfbk")
	list(&sfbk, "sdta", sdta)
	list(&sfbk, "pdta", pdta)
	riff := []byte("RIFF")
	u32(&riff, uint32(len(sfbk)))
	riff = append(riff, sfbk...)
	sum := sha256.Sum256(riff)
	return riff, hex.EncodeToString(sum[:])
}

func TestPC386MPU401StagedDefaultAndDisabled(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	r, _ := mixedMenuTest(t)
	loader, err := r.f.loader.WithDE25StandardCores()
	if err != nil {
		t.Fatal(err)
	}
	r.f.loader = loader
	r.f.s.state.loader = loader
	r.f.loader.boot.cpu = r.f.cpu

	store, lfs := newLibraryTestStore(t, r, fstest.MapFS{})
	if err := store.SetLibraryDataRoots(packagestore.FESData3CoreDataRoot, packagestore.FESData3MediaDataRoot, packagestore.FESData3StagedDiskImagesRoot); err != nil {
		t.Fatal(err)
	}
	if err := store.SetSoundFontsRoot(packagestore.FESData3SoundFontsRoot); err != nil {
		t.Fatal(err)
	}
	r.f.s.state.store = store

	pc386Spec, _ := runtimeadmission.FindDE25StandardCore("fes.pc386")
	fwSize := 0
	if len(pc386Spec.FirmwareBytes) > 0 {
		fwSize = int(pc386Spec.FirmwareBytes[0])
	}
	req, files, _, _ := standardPackageFixture(t, loader, pc386Spec, fwSize, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	romIn := files[req.Path]
	if len(req.Sources) > 0 {
		romIn, err = corepackage.WriteROMInput(corepackage.ROMInput{Package: romIn, ROM: files[req.Sources[0].Path]})
		if err != nil {
			t.Fatal(err)
		}
	}
	minor, caps, _ := runtimeadmission.DE25StandardCoreCapabilities("fes.pc386")
	pc386Port := newStandardMockPort(r.f.cpu.computerCPU, minor, caps, "0123456789abcdef0123456789abcdef", computer.Pc386MachineLayout.WordCount)
	pc386Port.fwExpectedBytes = uint32(fwSize)
	pc386Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	pc386Port.dataTag = uint16(cg.FesComputerPc386MachineTag)
	pc386Port.dataMajor = computer.Pc386MachineLayout.Major
	pc386Port.dataMinor = computer.Pc386MachineLayout.Minor
	r.f.cpu.port = pc386Port
	r.f.loader.boot.cpu = &batchedStandardCPU{reloadCPU: r.f.cpu, port: pc386Port}

	winMem := &fakeWindowMem{buf: make([]byte, int(cg.FesPc386Mpu401WindowOffset)+int(cg.FesPc386Mpu401WindowBytes))}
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
	sf2Bytes, sf2SHA := buildTestSF2(t)

	// Non-PC386 core with MIDI binding is rejected at admission.
	pcxtSpec, _ := runtimeadmission.FindDE25StandardCore("fes.pcxt-dos")
	pcxtReq, pcxtFiles, _, _ := standardPackageFixture(t, loader, pcxtSpec, 0, packagestore.TapeRequest{}, packagestore.TapeRequest{})
	pcxtIn := pcxtFiles[pcxtReq.Path]
	if len(pcxtReq.Sources) > 0 {
		pcxtIn, err = corepackage.WriteROMInput(corepackage.ROMInput{Package: pcxtIn, ROM: pcxtFiles[pcxtReq.Sources[0].Path]})
		if err != nil {
			t.Fatal(err)
		}
	}
	trueVal, falseVal := true, false
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(pcxtIn)), bytes.NewReader(pcxtIn), pcxtReq.PackageID, protocol.LibraryMachineBinding{
		GameID:      "pcxt-game",
		MidiEnabled: &trueVal,
	}); apiErr == nil || apiErr.Code != protocol.CodeUnsupportedOperation {
		t.Fatalf("expected CodeUnsupportedOperation for MIDI on non-pc386 core, got %+v", apiErr)
	}

	// Missing SoundFont rejected at admission.
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romIn)), bytes.NewReader(romIn), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "doom-gm",
		MidiEnabled: &trueVal,
		SoundFont:   &protocol.StagedSoundFont{SHA256: sf2SHA},
	}); apiErr == nil || apiErr.Code != protocol.CodeBadRequest || apiErr.Phase != "admission" {
		t.Fatalf("expected admission failure for missing SoundFont, got %+v", apiErr)
	}

	// Stage valid SoundFont and verify corrupt staged copy is removed at admission.
	if st, apiErr := target.StageSoundFont(ctx, sf2SHA, int64(len(sf2Bytes)), bytes.NewReader(sf2Bytes)); apiErr != nil || !st.Staged {
		t.Fatalf("StageSoundFont = %+v err=%v", st, apiErr)
	}
	lfs.MapFS[store.SoundFontPath(sf2SHA)].Data[100] ^= 0xff
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romIn)), bytes.NewReader(romIn), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "doom-gm",
		MidiEnabled: &trueVal,
		SoundFont:   &protocol.StagedSoundFont{SHA256: sf2SHA},
	}); apiErr == nil || apiErr.Code != protocol.CodeDigestMismatch || apiErr.Phase != "admission" {
		t.Fatalf("expected CodeDigestMismatch admission error for corrupt SoundFont, got %+v", apiErr)
	}
	if probe, pErr := target.SoundFont(ctx, sf2SHA); pErr != nil || probe.Staged {
		t.Fatalf("expected corrupt staged SoundFont removed, probe=%+v err=%v", probe, pErr)
	}

	// Re-stage valid SoundFont and launch with explicit SoundFont binding.
	if st, apiErr := target.StageSoundFont(ctx, sf2SHA, int64(len(sf2Bytes)), bytes.NewReader(sf2Bytes)); apiErr != nil || !st.Staged {
		t.Fatalf("StageSoundFont(re-stage) = %+v err=%v", st, apiErr)
	}
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romIn)), bytes.NewReader(romIn), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "doom-gm",
		MidiEnabled: &trueVal,
		SoundFont:   &protocol.StagedSoundFont{SHA256: sf2SHA},
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(explicit SF2): %+v", apiErr)
	}
	mpuOff := cg.FesPc386Mpu401WindowOffset
	loadU64 := func(off uint32) uint64 {
		return atomic.LoadUint64((*uint64)(unsafe.Pointer(&winMem.buf[off])))
	}
	storeU64 := func(off uint32, v uint64) {
		atomic.StoreUint64((*uint64)(unsafe.Pointer(&winMem.buf[off])), v)
	}
	ctl := loadU64(mpuOff)
	gen := uint16(ctl >> 32)
	if uint32(ctl) != cg.FesPc386Mpu401Magic || uint32(ctl>>48)&cg.FesPc386Mpu401HostCtlPcmEnableBit == 0 {
		t.Fatalf("expected MPU-401 PCM enabled, HostCtl=%#x", ctl)
	}
	// Inject MIDI Note On into TX ring, advance CorePcmConsumed so the worker
	// renders a fresh block past the initial silence fill, and confirm non-zero PCM.
	for i, b := range []byte{0x90, 60, 110} {
		storeU64(mpuOff+cg.FesPc386Mpu401TxRingOffset+uint32(i)*8, uint64(b))
	}
	storeU64(mpuOff+cg.FesPc386Mpu401CoreTxProducedOffset, (uint64(gen)<<32)|3)
	deadline := time.Now().Add(500 * time.Millisecond)
	nonZero := false
	for time.Now().Before(deadline) && !nonZero {
		hostProd := uint32(loadU64(mpuOff + cg.FesPc386Mpu401HostPcmProducedOffset))
		storeU64(mpuOff+cg.FesPc386Mpu401CorePcmConsumedOffset, (uint64(gen)<<32)|uint64(hostProd))
		for off := uint32(0); off < cg.FesPc386Mpu401PcmRingBytes; off += 8 {
			if loadU64(mpuOff+cg.FesPc386Mpu401PcmRingOffset+off) != 0 {
				nonZero = true
				break
			}
		}
		if !nonZero {
			time.Sleep(2 * time.Millisecond)
		}
	}
	if !nonZero {
		t.Fatal("expected non-zero PCM output after MIDI Note On")
	}
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}
	if afterCtl := loadU64(mpuOff); afterCtl != 0 {
		t.Fatalf("expected HostCtl zeroed on Stop, got %#x", afterCtl)
	}

	// MidiEnabled=false disables PCM (pcm_enable=0).
	pc386Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romIn)), bytes.NewReader(romIn), req.PackageID, protocol.LibraryMachineBinding{
		GameID:      "doom-gm",
		MidiEnabled: &falseVal,
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(midi off): %+v", apiErr)
	}
	ctlOff := loadU64(mpuOff)
	if uint32(ctlOff) != cg.FesPc386Mpu401Magic || uint32(ctlOff>>48)&cg.FesPc386Mpu401HostCtlPcmEnableBit != 0 {
		t.Fatalf("expected pcm_enable=0 when MIDI disabled, HostCtl=%#x", ctlOff)
	}
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}

	// Auto-discovery picks up fesdata3/soundfonts/default.sf2.
	lfs.MapFS[packagestore.FESData3SoundFontsRoot+"/default.sf2"] = &fstest.MapFile{Data: sf2Bytes}
	pc386Port.fwState = uint16(cg.FesFirmwareUploadStateEmpty)
	if _, apiErr := target.LoadLibraryMachineCore(ctx, int64(len(romIn)), bytes.NewReader(romIn), req.PackageID, protocol.LibraryMachineBinding{
		GameID: "doom-gm",
	}); apiErr != nil {
		t.Fatalf("LoadLibraryMachineCore(default.sf2): %+v", apiErr)
	}
	ctlDef := loadU64(mpuOff)
	if uint32(ctlDef) != cg.FesPc386Mpu401Magic || uint32(ctlDef>>48)&cg.FesPc386Mpu401HostCtlPcmEnableBit == 0 {
		t.Fatalf("expected pcm_enable=1 from default.sf2 auto-discovery, HostCtl=%#x", ctlDef)
	}
	if _, stopErr := target.Stop(ctx); stopErr != nil {
		t.Fatal(stopErr)
	}
}
