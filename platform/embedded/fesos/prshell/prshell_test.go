// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash/crc32"
	"io/fs"
	"path"
	"sort"
	"strings"
	"testing"
	"time"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	rag "github.com/fes-system/fes/platform/embedded/fesos/runtimeadmission/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	"github.com/fes-system/fes/platform/embedded/fesos/wdt"
	"github.com/fes-system/fes/sources/software/corepackage"
)

type fakePrIO struct {
	buildWords  [4]uint32
	status      uint32
	fault       uint32
	seq         uint32
	arg         uint32
	persona     uint32
	tornOnce    bool
	badIdentity bool
	onFreeze    func()
	onResume    func()
}

func newFakePrIO(buildID string) *fakePrIO {
	words, _ := ParseBuildWords(buildID)
	return &fakePrIO{
		buildWords: words,
		status:     cg.FesDe25PrControlStatusReady | cg.FesDe25PrControlStatusFrozen,
	}
}

func (f *fakePrIO) Read32(off uint32) (uint32, error) {
	switch off {
	case cg.FesDe25PrControlIdOffset:
		if f.badIdentity {
			return 0xdeadbeef, nil
		}
		return cg.FesDe25PrControlIdentity, nil
	case cg.FesDe25PrControlVersionOffset:
		return cg.FesDe25PrControlVersion, nil
	case cg.FesDe25PrControlStatusOffset:
		return f.status, nil
	case cg.FesDe25PrControlFaultOffset:
		return f.fault, nil
	case cg.FesDe25PrControlCompletedSeqOffset:
		if f.tornOnce {
			f.tornOnce = false
			return f.seq ^ 1, nil
		}
		return f.seq, nil
	case cg.FesDe25PrControlPersonaIdOffset:
		return f.persona, nil
	case cg.FesDe25PrControlBuildId0Offset:
		return f.buildWords[3], nil
	case cg.FesDe25PrControlBuildId1Offset:
		return f.buildWords[2], nil
	case cg.FesDe25PrControlBuildId2Offset:
		return f.buildWords[1], nil
	case cg.FesDe25PrControlBuildId3Offset:
		return f.buildWords[0], nil
	case cg.FesDe25PrControlTimeoutCyclesOffset:
		return cg.FesDe25PrControlTimeoutCycles, nil
	default:
		return 0, nil
	}
}

func (f *fakePrIO) Write32(off, val uint32) error {
	switch off {
	case cg.FesDe25PrControlArgumentOffset:
		f.arg = val
	case cg.FesDe25PrControlCommandOffset:
		op := val >> cg.FesDe25PrControlCommandShift
		seq := val & cg.FesDe25PrControlSequenceMask
		switch op {
		case cg.FesDe25PrControlCommandFreeze:
			f.status = cg.FesDe25PrControlStatusReady | cg.FesDe25PrControlStatusFrozen
			f.seq = seq
			if f.onFreeze != nil {
				f.onFreeze()
			}
		case cg.FesDe25PrControlCommandResume:
			f.status = cg.FesDe25PrControlStatusReady | cg.FesDe25PrControlStatusRunning
			f.persona = f.arg
			f.seq = seq
			if f.onResume != nil {
				f.onResume()
			}
		}
	}
	return nil
}

type fakeBridgeIO struct {
	pr              *fakePrIO
	gpo             uint32
	gpi             uint32
	winOpen         bool
	abiTag          uint16
	persona         uint32
	caps            uint32
	resets          int
	firmware        []byte
	firmwareSize    uint32
	firmwareCRC     uint32
	firmwareReady   bool
	corruptFirmware bool
	commands        []uint32
	exchanges       [][3]uint32
}

func (b *fakeBridgeIO) Read32(off uint32) (uint32, error) {
	switch off {
	case bridgeComputerGpoOffset:
		return b.gpo, nil
	case bridgeComputerGpiOffset:
		return b.gpi, nil
	case bridgeComputerStatusOffset:
		v := uint32(0x4) // window_idle
		if b.pr.status&cg.FesDe25PrControlStatusFrozen == 0 {
			v |= bridgeStatusNotFrozen
		}
		if b.winOpen {
			v |= 0x2
		}
		return v, nil
	default:
		return 0, nil
	}
}

func (b *fakeBridgeIO) Write32(off, val uint32) error {
	if off != bridgeComputerGpoOffset {
		return errors.New("unexpected write offset")
	}
	b.gpo = val
	req := val & cg.FesComputerRequestMask
	opcode := (val & cg.FesComputerOpcodeMask) >> 24
	index := (val & cg.FesComputerIndexMask) >> 16
	arg := uint16(val & cg.FesComputerArgumentMask)

	var ackMask uint32
	if req != 0 {
		ackMask = cg.FesComputerAckMask
	}
	var resp uint16
	var gpError uint32
	b.commands = append(b.commands, opcode)
	b.exchanges = append(b.exchanges, [3]uint32{opcode, index, uint32(arg)})
	switch opcode {
	case cg.FesFirmwareUploadOpcodeInfo:
		if b.firmwareSize == 0 {
			gpError = cg.FesComputerErrorMask
			resp = uint16(cg.FesComputerErrorInvalidOpcode)
			break
		}
		switch index {
		case cg.FesFirmwareUploadInfoBytesLow:
			resp = uint16(b.firmwareSize)
		case cg.FesFirmwareUploadInfoBytesHigh:
			resp = uint16(b.firmwareSize >> 16)
		case cg.FesFirmwareUploadInfoState:
			if b.firmwareReady {
				resp = uint16(cg.FesFirmwareUploadStateReady)
			}
		case cg.FesFirmwareUploadInfoReceivedLow:
			resp = uint16(len(b.firmware))
		case cg.FesFirmwareUploadInfoReceivedHigh:
			resp = uint16(uint32(len(b.firmware)) >> 16)
		}
	case cg.FesFirmwareUploadOpcodeBegin:
		if index == 0 {
			b.firmware = nil
			b.firmwareReady = false
		}
		if index == 2 {
			b.firmwareCRC = uint32(arg)
		}
		if index == 3 {
			b.firmwareCRC |= uint32(arg) << 16
		}
	case cg.FesFirmwareUploadOpcodeData:
		if b.corruptFirmware && len(b.firmware) == 0 {
			arg ^= 1
		}
		b.firmware = append(b.firmware, byte(arg), byte(arg>>8))
	case cg.FesFirmwareUploadOpcodeCommit:
		if uint32(len(b.firmware)) != b.firmwareSize || crc32.ChecksumIEEE(b.firmware) != b.firmwareCRC {
			gpError = cg.FesComputerErrorMask
			resp = uint16(cg.FesComputerErrorInvalidArgument)
		} else {
			b.firmwareReady = true
		}
	case cg.FesComputerOpcodeKeyboardEvent:
		resp = uint16(cg.FesComputerKeyboardStatusAcceptedMask)
	case cg.FesComputerOpcodeKeyboardStatus:
		resp = 0
	case cg.FesComputerOpcodeIdentity:
		bhex := make([]byte, 16)
		raw, _ := hex.DecodeString(strings.Repeat("0", 24) + hex32(b.persona))
		copy(bhex, raw)
		switch index {
		case cg.FesComputerIdentityMagic0Index:
			resp = uint16(cg.FesComputerIdentityMagic0)
		case cg.FesComputerIdentityMagic1Index:
			resp = uint16(cg.FesComputerIdentityMagic1)
		case cg.FesComputerIdentityTransportMajorIndex:
			resp = uint16(cg.FesComputerTransportMajor)
		case cg.FesComputerIdentityTransportMinorIndex:
			resp = uint16(cg.FesComputerTransportMinor)
		case cg.FesComputerIdentityAbiTagIndex:
			if b.abiTag != 0 {
				resp = b.abiTag
			} else {
				resp = uint16(cg.FesComputerABITag)
			}
		case cg.FesComputerIdentityAbiMajorIndex:
			resp = uint16(cg.FesComputerABIMajor)
		case cg.FesComputerIdentityAbiMinorIndex:
			if b.abiTag != 0 && b.abiTag != uint16(cg.FesComputerABITag) {
				resp = 0
			} else {
				resp = uint16(cg.FesComputerABIMinor)
			}
		case cg.FesComputerIdentityCapabilitiesIndex:
			resp = uint16(b.caps)
		case cg.FesComputerIdentityCapabilitiesHighIndex:
			resp = uint16(b.caps >> 16)
		default:
			if idx := int(index) - int(cg.FesComputerIdentityBuildIDStartIndex); idx >= 0 && idx < 8 {
				resp = uint16(bhex[idx*2]) | uint16(bhex[idx*2+1])<<8
			}
		}
	case cg.FesComputerOpcodeExecution:
		b.resets++
		_ = arg
		resp = 0
	}
	b.gpi = cg.FesComputerSignature | ackMask | gpError | uint32(resp)
	return nil
}

func hex32(v uint32) string {
	var b [4]byte
	b[0] = byte(v >> 24)
	b[1] = byte(v >> 16)
	b[2] = byte(v >> 8)
	b[3] = byte(v)
	return hex.EncodeToString(b[:])
}

func makeSyntheticBundleMembers(t *testing.T, priv ed25519.PrivateKey) map[string][]byte {
	t.Helper()
	staticParams := map[string]any{
		"clock_reset_sha256":    "b3c7fb4298eef9ea81ed983633dd4eb527fb55423d73d0d605f24129c774ccc6",
		"contract":              "de25-hdmi-pr-shell-v1",
		"device":                "A5EB013BB23BE4SCS",
		"hps_initialization":    "HPS FIRST",
		"interface_sha256":      "72198f9f9e2b86c4d4c53b582275c1a29f9457d3f63d8f593611642493045209",
		"pixel_clock_hz":        74250000,
		"placement":             "X2 Y5 X100 Y49",
		"programming_profile":   "de25-linux-computer-v1",
		"routing":               "X1 Y4 X101 Y50",
		"source_closure_policy": "tracked-source-v1",
		"system_clock_hz":       100000000,
	}
	recordParams := map[string]any{"identity_policy": "design-v1", "personas": "idle,zx81,486sx"}
	for k, v := range staticParams {
		recordParams[k] = v
	}
	paramsRaw, _ := json.Marshal(recordParams)
	paramsJSON := string(paramsRaw)
	srcJSON := `{"a.v":"` + strings.Repeat("0", 64) + `"}`
	toolsJSON := `{"quartus":"26.3"}`
	staticShellObj := map[string]any{
		"format":        1,
		"kind":          "de25-hdmi-pr-static-shell",
		"parameters":    staticParams,
		"source_inputs": map[string]any{"a.v": strings.Repeat("0", 64)},
		"tools":         map[string]any{"quartus": "26.3"},
	}
	staticShellRaw, _ := json.Marshal(staticShellObj)
	bi := `{"format":2,"parameters":` + paramsJSON + `,"source_inputs":` + srcJSON + `,"tools":` + toolsJSON + `}`
	var bv jsonVal
	var err error
	bv, err = parseStrictJSONObject([]byte(bi))
	if err != nil {
		t.Fatal(err)
	}
	recCanon, _ := canonicalJSON(bv, false)
	recCanon = append(recCanon, '\n')
	recHash := sha256Hex(recCanon)

	design := jsonVal{kind: kindObject, obj: []jsonEntry{
		bv.obj[0],
		{key: "source_inputs", val: bv.obj[2].val},
		{key: "parameters", val: bv.obj[1].val},
	}}
	desCanon, _ := canonicalJSON(design, false)
	desHash := domainDigest("fes-design-v1", desCanon)
	buildID := desHash[:32]
	ctrlBuildID, err := ControlBuildIDForStaticShell(staticShellRaw)
	if err != nil {
		t.Fatal(err)
	}

	biFull := `{"format":2,"identities":{"design":"` + desHash + `","record":"` + recHash + `"},"parameters":` + paramsJSON + `,"source_inputs":` + srcJSON + `,"tools":` + toolsJSON + `}`

	shellBytes := []byte("SHELL-RBF-BYTES-1234")
	idleBytes := []byte("IDLE-RBF-BYTES-1234")
	zxBytes := []byte("ZX81-RBF-BYTES-1234")
	sxBytes := []byte("486SX-RBF-BYTES-1234")
	pofHash := strings.Repeat("a", 64)
	rootQDB := strings.Repeat("b", 64)

	shellSHA := sha256Hex(shellBytes)
	mkSel := func(p []byte, hw uint32) map[string]any {
		return map[string]any{
			"base_sha256":        shellSHA,
			"clock_reset_sha256": expectedClockResetSHA,
			"control_build_id":   ctrlBuildID,
			"hardware_id":        hw,
			"interface_sha256":   expectedInterfaceSHA,
			"persona_sha256":     sha256Hex(p),
			"pof0_hash":          pofHash,
			"root_qdb_sha256":    rootQDB,
		}
	}

	manNoPkg := map[string]any{
		"build_id":           buildID,
		"clock_reset_sha256": expectedClockResetSHA,
		"contract":           contractName,
		"control_build_id":   ctrlBuildID,
		"csr_offsets": map[string]any{
			"fes_pr_bridge_computer": "0x10300",
			"fes_pr_bridge_win_ctrl": "0x10400",
			"fes_pr_control":         "0x10700",
		},
		"device":           deviceName,
		"format":           bundleFormat,
		"interface_sha256": expectedInterfaceSHA,
		"kind":             bundleKind,
		"personas": []any{
			map[string]any{"id": "idle", "core_id": "fes.menu", "file": "persona_idle.rbf", "sha256": sha256Hex(idleBytes), "size": len(idleBytes), "hardware_id": IdlePersonaID, "selection": mkSel(idleBytes, IdlePersonaID)},
			map[string]any{"id": "zx81", "core_id": "fes.zx81", "file": "persona_zx81.rbf", "sha256": sha256Hex(zxBytes), "size": len(zxBytes), "hardware_id": uint32(0xc0030002), "selection": mkSel(zxBytes, 0xc0030002)},
			map[string]any{"id": "486sx", "core_id": "fes.pc386", "file": "persona_486sx.rbf", "sha256": sha256Hex(sxBytes), "size": len(sxBytes), "hardware_id": uint32(0xc0030003), "selection": mkSel(sxBytes, 0xc0030003)},
		},
		"pof0":                map[string]any{"region_id": expectedRegionID, "hash": pofHash},
		"programming_profile": programmingProfileName,
		"root_qdb_sha256":     rootQDB,
		"shell":               map[string]any{"file": "shell.core.rbf", "sha256": shellSHA, "size": len(shellBytes)},
		"static_shell":        staticShellObj,
	}
	rawNoPkg, _ := json.Marshal(manNoPkg)
	mv, _ := parseStrictJSONObject(rawNoPkg)
	mc, _ := canonicalJSON(mv, true)
	pkgID := domainDigest("fes-hdmi-pr-shell-bundle-v1", mc)
	manNoPkg["package_id"] = pkgID
	manRaw, _ := json.Marshal(manNoPkg)

	mkRev := func(persona bool) map[string]any {
		r := map[string]any{
			"pof0":              map[string]any{"region_id": expectedRegionID, "hash": pofHash},
			"sta_negative_rows": 0,
			"sta_rows":          10,
			"sta_worst_slack":   0.1,
			"status":            "pass",
		}
		if persona {
			r["integrity"] = "OK"
			r["root_partition_reused"] = true
		}
		return r
	}
	tsObj := map[string]any{
		"contract":                 contractName,
		"format":                   1,
		"package_timing_admission": true,
		"pof0":                     map[string]any{"region_id": expectedRegionID, "hash": pofHash},
		"revisions": map[string]any{
			"pr_base_b2":       mkRev(false),
			"persona_idle_b2":  mkRev(true),
			"persona_zx81_b2":  mkRev(true),
			"persona_486sx_b2": mkRev(true),
		},
	}
	tsRaw, _ := json.Marshal(tsObj)

	members := map[string][]byte{
		"build-inputs.json":   []byte(biFull),
		"manifest.json":       manRaw,
		"timing-signoff.json": tsRaw,
		"shell.core.rbf":      shellBytes,
		"persona_idle.rbf":    idleBytes,
		"persona_zx81.rbf":    zxBytes,
		"persona_486sx.rbf":   sxBytes,
	}
	if priv != nil {
		pub := priv.Public().(ed25519.PublicKey)
		biSHA := sha256Hex([]byte(biFull))
		tsSHA := sha256Hex(tsRaw)
		sig := ed25519.Sign(priv, SigningPayload(pkgID, biSHA, tsSHA))
		sigDoc, _ := json.Marshal(map[string]any{
			"algorithm":             "ed25519",
			"build_inputs_sha256":   biSHA,
			"format":                1,
			"key_id":                KeyID(pub),
			"package_id":            pkgID,
			"signature":             base64.StdEncoding.EncodeToString(sig),
			"timing_signoff_sha256": tsSHA,
		})
		members["signature.json"] = sigDoc
	}
	return members
}

type memFS struct {
	files map[string][]byte
	dirs  map[string]struct{}
}

func newMemFS() *memFS {
	return &memFS{files: map[string][]byte{}, dirs: map[string]struct{}{".": {}}}
}

type memInfo struct {
	name string
	size int64
	dir  bool
}

func (i memInfo) Name() string       { return path.Base(i.name) }
func (i memInfo) Size() int64        { return i.size }
func (i memInfo) Mode() fs.FileMode  { return 0o444 }
func (i memInfo) ModTime() time.Time { return time.Time{} }
func (i memInfo) IsDir() bool        { return i.dir }
func (i memInfo) Sys() any           { return nil }
func (i memInfo) Type() fs.FileMode  { return 0 }
func (i memInfo) Info() (fs.FileInfo, error) {
	return i, nil
}

type memEOFFile struct {
	*bytes.Reader
	name string
	size int64
}

func (f *memEOFFile) Stat() (fs.FileInfo, error) {
	return memInfo{name: f.name, size: f.size}, nil
}
func (f *memEOFFile) Close() error { return nil }

func (m *memFS) Open(name string) (fs.File, error) {
	cleaned := path.Clean(name)
	data, ok := m.files[cleaned]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return &memEOFFile{Reader: bytes.NewReader(data), name: cleaned, size: int64(len(data))}, nil
}

func (m *memFS) CreateFile(_ context.Context, name string, data []byte) error {
	cleaned := path.Clean(name)
	if _, ok := m.files[cleaned]; ok {
		return fs.ErrExist
	}
	m.files[cleaned] = append([]byte(nil), data...)
	return nil
}

func (m *memFS) ReplaceFile(_ context.Context, name string, data []byte) error {
	cleaned := path.Clean(name)
	m.files[cleaned] = append([]byte(nil), data...)
	return nil
}

func (m *memFS) RemoveFile(_ context.Context, name string) error {
	cleaned := path.Clean(name)
	if _, ok := m.files[cleaned]; !ok {
		return fs.ErrNotExist
	}
	delete(m.files, cleaned)
	return nil
}

func (m *memFS) MkdirAll(_ context.Context, name string) error {
	cleaned := path.Clean(name)
	m.dirs[cleaned] = struct{}{}
	return nil
}

func (m *memFS) ReadDir(name string) ([]fs.DirEntry, error) {
	cleaned := path.Clean(name)
	if _, ok := m.dirs[cleaned]; !ok {
		return nil, fs.ErrNotExist
	}
	prefix := cleaned + "/"
	if cleaned == "." {
		prefix = ""
	}
	var names []string
	for k := range m.files {
		if strings.HasPrefix(k, prefix) {
			rest := strings.TrimPrefix(k, prefix)
			if !strings.ContainsRune(rest, '/') {
				names = append(names, rest)
			}
		}
	}
	sort.Strings(names)
	out := make([]fs.DirEntry, 0, len(names))
	for _, n := range names {
		out = append(out, memInfo{name: n, size: int64(len(m.files[prefix+n]))})
	}
	return out, nil
}

func TestBundleVerifySignatureAndStore(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	members := makeSyntheticBundleMembers(t, priv)
	archive, err := BuildTestArchive(members)
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	bundle, err := VerifyArchive(ctx, int64(len(archive)), bytes.NewReader(archive), VerifyOptions{
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
	}, "installed")
	if err != nil {
		t.Fatalf("VerifyArchive: %v", err)
	}
	if !bundle.Info.Signed || len(bundle.Personas) != 3 {
		t.Fatalf("unexpected bundle info: %+v", bundle.Info)
	}

	otherPub, _, _ := ed25519.GenerateKey(nil)
	if _, err := VerifyArchive(ctx, int64(len(archive)), bytes.NewReader(archive), VerifyOptions{
		TrustedKeys:      []ed25519.PublicKey{otherPub},
		RequireSignature: true,
	}, "installed"); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("expected ErrInvalidSignature, got %v", err)
	}

	fsys := newMemFS()
	store, err := OpenStore(fsys, StoreConfig{
		Verify: VerifyOptions{TrustedKeys: []ed25519.PublicKey{pub}, RequireSignature: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	info, created, err := store.Install(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil || !created {
		t.Fatalf("Install: created=%t err=%v", created, err)
	}
	if _, created2, err := store.Install(ctx, int64(len(archive)), bytes.NewReader(archive)); err != nil || created2 {
		t.Fatalf("duplicate Install: created=%t err=%v", created2, err)
	}
	if _, err := store.Select(ctx, info.PackageID); err != nil {
		t.Fatalf("Select: %v", err)
	}
	if err := store.Remove(ctx, info.PackageID, ""); !errors.Is(err, ErrBundleSelected) {
		t.Fatalf("expected ErrBundleSelected, got %v", err)
	}
	sel, err := store.Selected(ctx)
	if err != nil || sel.PackageID != info.PackageID {
		t.Fatalf("Selected mismatch: %+v err=%v", sel, err)
	}
	inv, err := store.List(ctx)
	if err != nil || len(inv.Bundles) != 1 || inv.SelectedPackageID != info.PackageID {
		t.Fatalf("List mismatch: %+v err=%v", inv, err)
	}
}

type fakeSessionHardware struct {
	pr           *fakePrIO
	bridge       *fakeBridgeIO
	scanoutOn    bool
	windowOpen   bool
	zeroed       bool
	staticLoads  int
	partialLoads int
	released     int
	failPartial  bool
	nextBuildID  string
}

func (h *fakeSessionHardware) ProgramStaticShell(_ context.Context, _ []byte, buildWords [4]uint32) error {
	h.staticLoads++
	if h.nextBuildID != "" {
		h.pr.buildWords = newFakePrIO(h.nextBuildID).buildWords
		h.nextBuildID = ""
	}
	_ = buildWords
	h.pr.status = cg.FesDe25PrControlStatusReady | cg.FesDe25PrControlStatusFrozen
	h.pr.seq = 0
	h.pr.persona = 0
	return nil
}

func (h *fakeSessionHardware) ProgramPersona(_ context.Context, p Persona) error {
	if h.failPartial {
		return errors.New("injected SDM error")
	}
	h.partialLoads++
	h.bridge.persona = p.HardwareID
	if p.HardwareID == 0xc0030003 {
		h.bridge.caps = cg.FesComputerCapabilityMemoryHpsDdr | cg.FesComputerCapabilityPc386Machine | cg.FesComputerCapabilityRtcWallClock
	} else {
		h.bridge.caps = cg.FesComputerCapabilityVideoFixed720p60 | cg.FesComputerCapabilityKeyboardHid
	}
	return nil
}

func (h *fakeSessionHardware) ReleaseConfiguration(context.Context) error {
	h.released++
	return nil
}

func (h *fakeSessionHardware) Start(context.Context, [4]uint32) error {
	h.scanoutOn = true
	return nil
}

func (h *fakeSessionHardware) PollScanout(context.Context) (scanout.SessionScanoutInfo, error) {
	return scanout.SessionScanoutInfo{Configured: h.scanoutOn, Enabled: h.scanoutOn}, nil
}

func (h *fakeSessionHardware) PublishSlot(context.Context, uint8) (scanout.SessionScanoutInfo, error) {
	return scanout.SessionScanoutInfo{Configured: h.scanoutOn, Enabled: h.scanoutOn}, nil
}

func (h *fakeSessionHardware) Revoke(context.Context) error {
	h.scanoutOn = false
	return nil
}

func (h *fakeSessionHardware) IsOpen() bool { return h.windowOpen }
func (h *fakeSessionHardware) Open(context.Context, [4]uint32) error {
	h.windowOpen = true
	h.bridge.winOpen = true
	return nil
}
func (h *fakeSessionHardware) ZeroPc386GuestMemory(context.Context) error {
	h.zeroed = true
	return nil
}
func (h *fakeSessionHardware) ReleaseAfterQuiesce(context.Context) error {
	h.windowOpen = false
	h.bridge.winOpen = false
	return nil
}

type recordingPersonaMedia struct {
	hw          *fakeSessionHardware
	prepared    bool
	saved       bool
	stopped     bool
	failPrepare bool
	failSave    bool
	failStop    bool
}

func (m *recordingPersonaMedia) held() bool {
	for i := len(m.hw.bridge.exchanges) - 1; i >= 0; i-- {
		ex := m.hw.bridge.exchanges[i]
		if ex[0] == cg.FesComputerOpcodeExecution {
			return ex[2] == cg.FesComputerExecutionHoldReset
		}
	}
	return false
}

func (m *recordingPersonaMedia) Prepare(_ context.Context, _ corepackage.Descriptor, _ uint32, _ *BridgeGP, _ HPSWindowBackend) error {
	if !m.hw.windowOpen || !m.held() {
		return errors.New("media prepared without a held machine and open window")
	}
	m.prepared = true
	if m.failPrepare {
		return errors.New("injected media prepare failure")
	}
	return nil
}

func (m *recordingPersonaMedia) Save(_ context.Context, _ *BridgeGP) error {
	if !m.hw.windowOpen || m.held() || m.hw.pr.status&cg.FesDe25PrControlStatusRunning == 0 {
		return errors.New("media saved without a running machine and open window")
	}
	if m.failSave {
		return errors.New("injected media save failure")
	}
	m.saved = true
	return nil
}

func (m *recordingPersonaMedia) Stop(context.Context) error {
	if !m.hw.windowOpen || !m.held() || m.hw.pr.status&cg.FesDe25PrControlStatusFrozen == 0 {
		return errors.New("media stopped without held execution, frozen slot and open window")
	}
	if !m.failPrepare && !m.saved {
		return errors.New("media stopped before saving")
	}
	if m.failStop {
		return errors.New("injected media stop failure")
	}
	m.stopped = true
	return nil
}

func TestSessionPersonaMediaHeldAndSavedBeforeWindowRelease(t *testing.T) {
	for _, transition := range []string{"idle", "shutdown"} {
		for _, failure := range []string{"none", "save", "stop", "prepare"} {
			t.Run(transition+"_"+failure, func(t *testing.T) {
				ctx := context.Background()
				archive, err := BuildTestArchive(makeSyntheticBundleMembers(t, nil))
				if err != nil {
					t.Fatal(err)
				}
				bundle, err := VerifyArchive(ctx, int64(len(archive)), bytes.NewReader(archive), VerifyOptions{}, "installed")
				if err != nil {
					t.Fatal(err)
				}
				prIO := newFakePrIO(bundle.ControlBuildID)
				bridgeIO := &fakeBridgeIO{pr: prIO, gpi: cg.FesComputerSignature}
				hw := &fakeSessionHardware{pr: prIO, bridge: bridgeIO}
				ctrl, err := NewController(ControllerConfig{IO: prIO, AllowCorePersonas: true, Yield: func() {}})
				if err != nil {
					t.Fatal(err)
				}
				gp, err := NewBridgeGP(BridgeGPConfig{IO: bridgeIO, Yield: func() {}})
				if err != nil {
					t.Fatal(err)
				}
				session, err := NewSession(SessionConfig{FPGA: hw, PRControl: ctrl, Scanout: hw, HPSWindow: hw, GP: gp})
				if err != nil {
					t.Fatal(err)
				}
				if err := session.Start(ctx, bundle); err != nil {
					t.Fatal(err)
				}
				media := &recordingPersonaMedia{hw: hw, failPrepare: failure == "prepare", failSave: failure == "save", failStop: failure == "stop"}
				st, err := session.SwitchPersonaWithMedia(ctx, "zx81", true, nil, media)
				if failure == "prepare" {
					if err == nil || !media.stopped || !st.Poisoned || !hw.windowOpen {
						t.Fatalf("failed prepare must freeze and clean up media: status=%+v stopped=%t err=%v", st, media.stopped, err)
					}
					if err := session.Shutdown(ctx); err != nil {
						t.Fatalf("shutdown after failed prepare: %v", err)
					}
					return
				}
				if err != nil || !media.prepared || !st.CoreRunning {
					t.Fatalf("media launch: status=%+v prepared=%t err=%v", st, media.prepared, err)
				}
				before := hw.partialLoads
				if transition == "idle" {
					st, err = session.StopToIdle(ctx)
				} else {
					err = session.Shutdown(ctx)
					st = session.Status()
				}
				if failure != "none" {
					if err == nil || !st.Poisoned || !hw.windowOpen || hw.partialLoads != before {
						t.Fatalf("failure must retain the window and persona: status=%+v err=%v", st, err)
					}
					if failure == "save" && (media.held() || hw.pr.status&cg.FesDe25PrControlStatusRunning == 0) {
						t.Fatal("save failure must leave the machine running with its media attached")
					}
					media.failSave, media.failStop = false, false
					if err := session.Shutdown(ctx); err != nil {
						t.Fatalf("shutdown after media failure: %v", err)
					}
				} else if err != nil || !media.saved || !media.stopped || hw.windowOpen || (transition == "idle" && st.ActivePersona != "idle") || (transition == "shutdown" && st.Active) {
					t.Fatalf("media stop: status=%+v stopped=%t err=%v", st, media.stopped, err)
				}
			})
		}
	}
}

func TestSessionLifecycleAndFailures(t *testing.T) {
	members := makeSyntheticBundleMembers(t, nil)
	archive, err := BuildTestArchive(members)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	bundle, err := VerifyArchive(ctx, int64(len(archive)), bytes.NewReader(archive), VerifyOptions{}, "installed")
	if err != nil {
		t.Fatal(err)
	}

	prIO := newFakePrIO(bundle.ControlBuildID)
	prIO.tornOnce = true
	bridgeIO := &fakeBridgeIO{pr: prIO, gpi: cg.FesComputerSignature}
	hw := &fakeSessionHardware{pr: prIO, bridge: bridgeIO}

	prCtrl, err := NewController(ControllerConfig{IO: prIO, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: bridgeIO, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := NewSession(SessionConfig{
		FPGA:      hw,
		PRControl: prCtrl,
		Scanout:   hw,
		HPSWindow: hw,
		GP:        gp,
	})
	if err != nil {
		t.Fatal(err)
	}

	if err := sess.Start(ctx, bundle); err != nil {
		t.Fatalf("Start: %v", err)
	}
	st := sess.Status()
	if !st.Active || !st.ScanoutActive || st.ActivePersona != "idle" || st.ActivePersonaID != IdlePersonaID {
		t.Fatalf("unexpected start status: %+v", st)
	}

	st, err = sess.SwitchPersona(ctx, "zx81", false)
	if err != nil || st.ActivePersona != "zx81" || !st.CoreRunning || st.HotSwapCount != 1 {
		t.Fatalf("switch zx81 failed: st=%+v err=%v", st, err)
	}
	for _, opcode := range bridgeIO.commands {
		if opcode == cg.FesFirmwareUploadOpcodeBegin || opcode == cg.FesFirmwareUploadOpcodeData || opcode == cg.FesFirmwareUploadOpcodeCommit {
			t.Fatal("non-ROM persona uploaded firmware")
		}
	}
	persona, _ := bundle.FindPersona("zx81")
	persona.CoreID = "fes.atari-st"
	for _, image := range [][]byte{nil, {1, 2}} {
		before := hw.partialLoads
		got, err := sess.SwitchPersonaWithFirmware(ctx, "zx81", false, image)
		if !errors.Is(err, ErrInvalidRequest) || got.Poisoned || got.ActivePersona != "zx81" || !got.CoreRunning || hw.partialLoads != before {
			t.Fatalf("prevalidation: %+v %v", got, err)
		}
	}
	persona.CoreID = "fes.zx81"
	before := hw.partialLoads
	got, err := sess.SwitchPersonaWithFirmware(ctx, "zx81", false, []byte{1})
	if !errors.Is(err, ErrInvalidRequest) || got.Poisoned || got.ActivePersona != "zx81" || hw.partialLoads != before {
		t.Fatalf("non-ROM prevalidation: %+v %v", got, err)
	}
	bridgeIO.commands = nil
	persona, _ = bundle.FindPersona("zx81")
	persona.CoreID = "fes.spectrum"
	bridgeIO.firmwareSize = 16384
	image := make([]byte, 16384)
	for i := range image {
		image[i] = byte(i)
	}
	if _, err := sess.SwitchPersonaWithFirmware(ctx, "zx81", false, image); err != nil {
		t.Fatalf("firmware switch: %v", err)
	}
	if !bytes.Equal(bridgeIO.firmware, image) {
		t.Fatal("uploaded firmware differs")
	}
	begin, data, commit, release := -1, -1, -1, -1
	for i, op := range bridgeIO.commands {
		switch op {
		case cg.FesFirmwareUploadOpcodeBegin:
			if begin < 0 {
				begin = i
			}
		case cg.FesFirmwareUploadOpcodeData:
			if data < 0 {
				data = i
			}
		case cg.FesFirmwareUploadOpcodeCommit:
			commit = i
		case cg.FesComputerOpcodeExecution:
			release = i
		}
	}
	if !(begin >= 0 && begin < data && data < commit && commit < release) {
		t.Fatalf("firmware command order: %v", bridgeIO.commands)
	}
	persona.CoreID = "fes.apple2"
	for _, bad := range [][]byte{nil, make([]byte, 8192)} {
		before := hw.partialLoads
		got, err := sess.SwitchPersonaWithFirmware(ctx, "zx81", false, bad)
		if !errors.Is(err, ErrInvalidRequest) || got.Poisoned || got.ActivePersona != "zx81" || hw.partialLoads != before {
			t.Fatalf("apple2 prevalidation: %+v %v", got, err)
		}
	}
	bridgeIO.commands = nil
	if _, err := sess.SwitchPersonaWithFirmware(ctx, "zx81", false, image); err != nil {
		t.Fatalf("apple2 firmware switch: %v", err)
	}
	if !bytes.Equal(bridgeIO.firmware, image) {
		t.Fatal("uploaded apple2 firmware differs")
	}
	bridgeIO.firmwareSize = 0
	persona.CoreID = "fes.zx81"

	st, err = sess.SwitchPersona(ctx, "486sx", true)
	if err != nil || st.ActivePersona != "486sx" || !st.WindowOpen || !hw.zeroed || st.HotSwapCount != 4 {
		t.Fatalf("switch 486sx failed: st=%+v zeroed=%t err=%v", st, hw.zeroed, err)
	}

	pc286Caps := uint32(cg.FesComputerCapabilityVideoFixed720p60 |
		cg.FesComputerCapabilityAudioPcmS16Stereo48k |
		cg.FesComputerCapabilityMemoryHpsDdr |
		cg.FesComputerCapabilityVideoSessionDisplay |
		cg.FesComputerCapabilityMediaAtaDisk |
		cg.FesComputerCapabilityKeyboardEvents)
	pc286Persona := Persona{
		ID:         "pc286",
		CoreID:     "fes.pc286",
		HardwareID: 0xc003000b,
		Size:       1024,
		SHA256:     strings.Repeat("a", 64),
	}
	pc286BridgeIO := &fakeBridgeIO{
		pr:      newFakePrIO(bundle.ControlBuildID),
		gpi:     cg.FesComputerSignature,
		persona: pc286Persona.HardwareID,
		caps:    pc286Caps,
	}
	pc286BridgeIO.pr.status = cg.FesDe25PrControlStatusRunning
	pc286GP, err := NewBridgeGP(BridgeGPConfig{IO: pc286BridgeIO, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := DiscoverPersona(ctx, pc286GP, pc286Persona, false); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected ErrInvalidRequest without HPS window for pc286, got %v", err)
	}
	pc286Desc, gotPC286Caps, err := DiscoverPersona(ctx, pc286GP, pc286Persona, true)
	if err != nil {
		t.Fatalf("DiscoverPersona pc286: %v", err)
	}
	if pc286Desc.Core.System != "pc286" || pc286Desc.ABI.ID != cg.FesComputerABIID || pc286Desc.ABI.Minor != 1 || gotPC286Caps != pc286Caps {
		t.Fatalf("unexpected pc286 descriptor: %+v caps=%#x", pc286Desc, gotPC286Caps)
	}
	for _, wantIface := range []string{
		cg.FesComputerInterfaceMemoryHpsDdrID,
		"fes.fabric.de25-hps-window",
		cg.FesComputerInterfaceMediaAtaDiskID,
		"fes.fabric.de25-ata-paged",
		cg.FesComputerInterfaceKeyboardEventsID,
	} {
		found := false
		for _, iface := range pc286Desc.Interfaces {
			if iface.ID == wantIface {
				found = true
				break
			}
		}
		if !found {
			t.Fatalf("pc286 descriptor missing %s: %+v", wantIface, pc286Desc.Interfaces)
		}
	}
	persona.CoreID = "fes.pc286"
	if got, err := sess.SwitchPersonaWithFirmware(ctx, "zx81", false, []byte{1}); !errors.Is(err, ErrInvalidRequest) || got.Poisoned {
		t.Fatalf("pc286 firmware rejection: %+v %v", got, err)
	}
	persona.CoreID = "fes.zx81"

	for _, tc := range []struct {
		id         string
		coreID     string
		system     string
		hwID       uint32
		abiTag     uint16
		wantABI    string
		caps       uint32
		wantIfaces []string
	}{
		{
			id:      "sg1000",
			coreID:  "fes.sg1000",
			system:  "sg1000",
			hwID:    0xc003000c,
			abiTag:  rag.FesApplicationABITag,
			wantABI: rag.FesApplicationABIID,
			caps: uint32(rag.FesApplicationCapabilityVideoFixed720p60 |
				rag.FesApplicationCapabilityMediaBlob |
				rag.FesApplicationCapabilityAudioPcmS16Stereo48k |
				rag.FesApplicationCapabilityGamepadPorts),
			wantIfaces: []string{
				rag.FesApplicationInterfaceVideoFixed720p60ID,
				rag.FesApplicationInterfaceMediaBlobID,
				rag.FesApplicationInterfaceAudioPcmS16Stereo48kID,
				rag.FesApplicationInterfaceGamepadPortsID,
			},
		},
		{
			id:      "coleco",
			coreID:  "fes.coleco",
			system:  "coleco",
			hwID:    0xc003000d,
			abiTag:  rag.FesApplicationABITag,
			wantABI: rag.FesApplicationABIID,
			caps: uint32(rag.FesApplicationCapabilityVideoFixed720p60 |
				rag.FesApplicationCapabilityMediaBlob |
				rag.FesApplicationCapabilityMediaBlobStream |
				rag.FesApplicationCapabilityAudioPcmS16Stereo48k |
				rag.FesApplicationCapabilityGamepadPorts |
				rag.FesApplicationCapabilityKeypadPorts),
			wantIfaces: []string{
				rag.FesApplicationInterfaceVideoFixed720p60ID,
				rag.FesApplicationInterfaceMediaBlobID,
				rag.FesApplicationInterfaceMediaBlobStreamID,
				rag.FesApplicationInterfaceAudioPcmS16Stereo48kID,
				rag.FesApplicationInterfaceGamepadPortsID,
				rag.FesApplicationInterfaceKeypadPortsID,
			},
		},
		{
			id:      "sms",
			coreID:  "fes.sms",
			system:  "sms",
			hwID:    0xc003000e,
			abiTag:  rag.FesSimpleComputerABITag,
			wantABI: rag.FesSimpleComputerABIID,
			caps: uint32(rag.FesSimpleComputerCapabilityKeyboard |
				rag.FesSimpleComputerCapabilityVideoFixed720p60 |
				rag.FesSimpleComputerCapabilityMediaBlob |
				rag.FesSimpleComputerCapabilityMediaBlobStream |
				rag.FesSimpleComputerCapabilityAudioPcmS16Stereo48k),
			wantIfaces: []string{
				rag.FesSimpleComputerInterfaceKeyboardID,
				rag.FesSimpleComputerInterfaceVideoFixed720p60ID,
				rag.FesSimpleComputerInterfaceMediaBlobID,
				rag.FesSimpleComputerInterfaceMediaBlobStreamID,
				rag.FesSimpleComputerInterfaceAudioPcmS16Stereo48kID,
			},
		},
	} {
		p := Persona{
			ID:         tc.id,
			CoreID:     tc.coreID,
			HardwareID: tc.hwID,
			Size:       1024,
			SHA256:     strings.Repeat("b", 64),
		}
		bio := &fakeBridgeIO{
			pr:      newFakePrIO(bundle.ControlBuildID),
			gpi:     cg.FesComputerSignature,
			abiTag:  tc.abiTag,
			persona: p.HardwareID,
			caps:    tc.caps,
		}
		bio.pr.status = cg.FesDe25PrControlStatusRunning
		gpClient, err := NewBridgeGP(BridgeGPConfig{IO: bio, Yield: func() {}})
		if err != nil {
			t.Fatal(err)
		}
		desc, gotCaps, err := DiscoverPersona(ctx, gpClient, p, false)
		if err != nil {
			t.Fatalf("DiscoverPersona %s: %v", tc.id, err)
		}
		if desc.Core.System != tc.system || desc.ABI.ID != tc.wantABI || desc.ABI.Minor != 0 || gotCaps != tc.caps {
			t.Fatalf("unexpected %s descriptor: %+v caps=%#x", tc.id, desc, gotCaps)
		}
		for _, wantIface := range tc.wantIfaces {
			found := false
			for _, iface := range desc.Interfaces {
				if iface.ID == wantIface {
					found = true
					break
				}
			}
			if !found {
				t.Fatalf("%s descriptor missing %s: %+v", tc.id, wantIface, desc.Interfaces)
			}
		}
	}

	st, err = sess.StopToIdle(ctx)
	if err != nil || st.ActivePersona != "idle" || st.WindowOpen || st.CoreRunning || st.HotSwapCount != 5 {
		t.Fatalf("stop_to_idle failed: st=%+v err=%v", st, err)
	}

	// Poisoning on failed partial programming never resumes slot.
	hw.failPartial = true
	if _, err := sess.SwitchPersona(ctx, "zx81", false); err == nil {
		t.Fatal("expected SwitchPersona failure on injected SDM fault")
	}
	if !sess.Status().Poisoned || !prCtrl.Poisoned() {
		t.Fatalf("expected poisoned session & controller")
	}
	if _, err := sess.StopToIdle(ctx); !errors.Is(err, ErrPoisoned) {
		t.Fatalf("expected ErrPoisoned on retry after poison, got %v", err)
	}
	if err := sess.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown after poison: %v", err)
	}
	if hw.released != 1 || hw.scanoutOn {
		t.Fatalf("unexpected shutdown cleanup: released=%d scanoutOn=%t", hw.released, hw.scanoutOn)
	}
}

func TestPRControlEdgeCases(t *testing.T) {
	ctx := context.Background()
	buildID := "0123456789abcdef0123456789abcdef"

	// Bad build identity poisons controller.
	ioBad := newFakePrIO(buildID)
	ioBad.badIdentity = true
	ctrlBad, err := NewController(ControllerConfig{IO: ioBad, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrlBad.Identify(ctx, buildID); !errors.Is(err, ErrCoreMismatch) || !ctrlBad.Poisoned() {
		t.Fatalf("expected ErrCoreMismatch + Poisoned, got %v poisoned=%t", err, ctrlBad.Poisoned())
	}

	// Sequence exhaustion rejects further commands and poisons.
	ioSeq := newFakePrIO(buildID)
	ioSeq.seq = cg.FesDe25PrControlSequenceMask
	ctrlSeq, err := NewController(ControllerConfig{IO: ioSeq, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrlSeq.Identify(ctx, buildID); err != nil {
		t.Fatalf("Identify: %v", err)
	}
	if err := ctrlSeq.Freeze(ctx); err == nil || !ctrlSeq.Poisoned() {
		t.Fatalf("expected exhaustion error + Poisoned, got %v poisoned=%t", err, ctrlSeq.Poisoned())
	}

	// Permanent hardware fault rejects snapshot and poisons.
	ioFault := newFakePrIO(buildID)
	ioFault.fault = cg.FesDe25PrControlFaultProtocol
	ioFault.status |= cg.FesDe25PrControlStatusFault
	ctrlFault, err := NewController(ControllerConfig{IO: ioFault, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := ctrlFault.Identify(ctx, buildID); err == nil || !ctrlFault.Poisoned() {
		t.Fatalf("expected fault error + Poisoned, got %v poisoned=%t", err, ctrlFault.Poisoned())
	}
}

type cacheCountingInfo struct {
	memInfo
	mtime time.Time
}

func (i cacheCountingInfo) ModTime() time.Time { return i.mtime }

type cacheCountingFile struct {
	*bytes.Reader
	info   cacheCountingInfo
	onRead func(int)
}

func (f *cacheCountingFile) Stat() (fs.FileInfo, error) { return f.info, nil }
func (f *cacheCountingFile) Close() error               { return nil }
func (f *cacheCountingFile) Read(p []byte) (int, error) {
	n, err := f.Reader.Read(p)
	if n > 0 && f.onRead != nil {
		f.onRead(n)
	}
	return n, err
}

type cacheCountingFS struct {
	*memFS
	mtimes       map[string]time.Time
	archiveReads int
}

func (c *cacheCountingFS) Open(name string) (fs.File, error) {
	cleaned := path.Clean(name)
	data, ok := c.files[cleaned]
	if !ok {
		return nil, fs.ErrNotExist
	}
	var cb func(int)
	if strings.HasSuffix(cleaned, shellExtension) {
		cb = func(n int) { c.archiveReads += n }
	}
	return &cacheCountingFile{
		Reader: bytes.NewReader(data),
		info: cacheCountingInfo{
			memInfo: memInfo{name: cleaned, size: int64(len(data))},
			mtime:   c.mtimes[cleaned],
		},
		onRead: cb,
	}, nil
}

func TestStoreInfoCacheListAndSelect(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	archive, err := BuildTestArchive(makeSyntheticBundleMembers(t, priv))
	if err != nil {
		t.Fatal(err)
	}

	t0 := time.Date(2026, time.December, 14, 9, 0, 0, 0, time.UTC)
	fsys := &cacheCountingFS{
		memFS:  newMemFS(),
		mtimes: map[string]time.Time{},
	}
	store, err := OpenStore(fsys, StoreConfig{})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	info, created, err := store.Install(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil || !created {
		t.Fatalf("Install: created=%t err=%v", created, err)
	}
	arcPath := store.root + "/" + info.PackageID + shellExtension
	fsys.mtimes[arcPath] = t0

	// First List warms the cache with the updated mtime, then subsequent List, Select, and duplicate Install hit cache with 0 archive bytes read.
	if inv, err := store.List(ctx); err != nil || len(inv.Bundles) != 1 {
		t.Fatalf("initial List: inv=%+v err=%v", inv, err)
	}
	fsys.archiveReads = 0

	if inv, err := store.List(ctx); err != nil || len(inv.Bundles) != 1 {
		t.Fatalf("cached List: inv=%+v err=%v", inv, err)
	}
	if fsys.archiveReads != 0 {
		t.Fatalf("cached List read %d archive bytes, want 0", fsys.archiveReads)
	}
	if _, err := store.Select(ctx, info.PackageID); err != nil {
		t.Fatalf("cached Select: %v", err)
	}
	if fsys.archiveReads != 0 {
		t.Fatalf("cached Select read %d archive bytes, want 0", fsys.archiveReads)
	}
	if _, created2, err := store.Install(ctx, int64(len(archive)), bytes.NewReader(archive)); err != nil || created2 {
		t.Fatalf("cached duplicate Install: created=%t err=%v", created2, err)
	}
	if fsys.archiveReads != 0 {
		t.Fatalf("cached duplicate Install read %d archive bytes, want 0", fsys.archiveReads)
	}

	// Mutating archive contents + mtime invalidates cache and forces full verification failure.
	fsys.files[arcPath][len(fsys.files[arcPath])/2] ^= 0xff
	fsys.mtimes[arcPath] = t0.Add(time.Second)
	if _, err := store.Select(ctx, info.PackageID); err == nil {
		t.Fatal("expected Select to fail after archive corruption + mtime bump")
	}
	if fsys.archiveReads == 0 {
		t.Fatal("expected cache invalidation on mtime change to re-read archive")
	}
}

type fatLikeReadDirInvalidFS struct {
	*memFS
}

func (f *fatLikeReadDirInvalidFS) ReadDir(name string) ([]fs.DirEntry, error) {
	cleaned := path.Clean(name)
	if _, ok := f.files[cleaned]; ok {
		return nil, fs.ErrInvalid
	}
	return f.memFS.ReadDir(name)
}

func TestSessionRestartAndResolveArchivePath(t *testing.T) {
	ctx := context.Background()
	members := makeSyntheticBundleMembers(t, nil)
	archive, err := BuildTestArchive(members)
	if err != nil {
		t.Fatal(err)
	}
	bundle, err := VerifyArchive(ctx, int64(len(archive)), bytes.NewReader(archive), VerifyOptions{}, "installed")
	if err != nil {
		t.Fatal(err)
	}

	// Verify Start -> SwitchPersona -> Shutdown -> Start works across reloads
	// including when control build ID changes on the new static shell.
	prIO := newFakePrIO(bundle.ControlBuildID)
	bridgeIO := &fakeBridgeIO{pr: prIO, gpi: cg.FesComputerSignature}
	hw := &fakeSessionHardware{pr: prIO, bridge: bridgeIO}
	prCtrl, err := NewController(ControllerConfig{IO: prIO, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: bridgeIO, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := NewSession(SessionConfig{
		FPGA:      hw,
		PRControl: prCtrl,
		Scanout:   hw,
		HPSWindow: hw,
		GP:        gp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Start(ctx, bundle); err != nil {
		t.Fatalf("first Start: %v", err)
	}
	if _, err := sess.SwitchPersona(ctx, "zx81", false); err != nil {
		t.Fatalf("first SwitchPersona: %v", err)
	}
	if err := sess.Shutdown(ctx); err != nil {
		t.Fatalf("Shutdown: %v", err)
	}

	otherBuild := "fedcba9876543210fedcba9876543210"
	bundle2 := *bundle
	bundle2.ControlBuildID = otherBuild
	bundle2.ControlWords = newFakePrIO(otherBuild).buildWords
	hw.nextBuildID = otherBuild
	if err := sess.Start(ctx, &bundle2); err != nil {
		t.Fatalf("second Start after Shutdown: %v", err)
	}

	// Verify Store.ResolvePath handles regular .fhshell files when ReadDir returns fs.ErrInvalid (matching fat.file.ReadDir).
	rawFS := newMemFS()
	if err := rawFS.CreateFile(ctx, "FES/CUSTOM.FHSHELL", archive); err != nil {
		t.Fatal(err)
	}
	store, err := OpenStore(&fatLikeReadDirInvalidFS{memFS: rawFS}, StoreConfig{Root: "FES/PRSHELL"})
	if err != nil {
		t.Fatal(err)
	}
	resolved, err := store.ResolvePath(ctx, "FES/CUSTOM.FHSHELL")
	if err != nil {
		t.Fatalf("ResolvePath archive with ErrInvalid ReadDir: %v", err)
	}
	if resolved.PackageID != bundle.PackageID {
		t.Fatalf("ResolvePath package_id=%q want %q", resolved.PackageID, bundle.PackageID)
	}
}

type chunkRecordingFS struct {
	*memFS
	chunkedCalls int
	lastTotal    int
}

func (c *chunkRecordingFS) ReplaceFileChunks(ctx context.Context, name string, chunks [][]byte, total int) error {
	c.chunkedCalls++
	c.lastTotal = total
	flat := make([]byte, 0, total)
	for _, chunk := range chunks {
		flat = append(flat, chunk...)
	}
	return c.memFS.ReplaceFile(ctx, name, flat)
}

func TestInstallChunksVerifyMetadataAndPrecheck(t *testing.T) {
	ctx := context.Background()
	members := makeSyntheticBundleMembers(t, nil)
	archive, err := BuildTestArchive(members)
	if err != nil {
		t.Fatal(err)
	}

	metaBundle, err := VerifyArchiveMetadata(ctx, int64(len(archive)), bytes.NewReader(archive), VerifyOptions{}, "installed")
	if err != nil {
		t.Fatalf("VerifyArchiveMetadata: %v", err)
	}
	if len(metaBundle.ShellPayload) != 0 || len(metaBundle.Members) != 0 {
		t.Fatalf("VerifyArchiveMetadata retained large payloads: shell=%d members=%d", len(metaBundle.ShellPayload), len(metaBundle.Members))
	}
	for _, p := range metaBundle.Personas {
		if len(p.Payload) != 0 {
			t.Fatalf("VerifyArchiveMetadata retained persona %q payload (%d bytes)", p.ID, len(p.Payload))
		}
	}

	recFS := &chunkRecordingFS{memFS: newMemFS()}
	store, err := OpenStore(recFS, StoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	var chunks [][]byte
	for off := 0; off < len(archive); off += 256 {
		end := min(off+256, len(archive))
		chunks = append(chunks, archive[off:end])
	}
	if _, _, err := store.InstallChunks(ctx, chunks, int64(len(archive)+1)); err == nil {
		t.Fatal("expected InstallChunks with mismatched total to fail")
	}
	info, created, err := store.InstallChunks(ctx, chunks, int64(len(archive)))
	if err != nil || !created {
		t.Fatalf("InstallChunks failed: created=%t err=%v", created, err)
	}
	if recFS.chunkedCalls != 1 || recFS.lastTotal != len(archive) {
		t.Fatalf("expected 1 ReplaceFileChunks call (%d bytes), got %d (%d bytes)", len(archive), recFS.chunkedCalls, recFS.lastTotal)
	}
	if info.PackageID != metaBundle.PackageID {
		t.Fatalf("InstallChunks package_id=%q want %q", info.PackageID, metaBundle.PackageID)
	}

	if _, err := store.Precheck(ctx, "", ""); !errors.Is(err, ErrNoSelection) {
		t.Fatalf("Precheck without selection err=%v, want ErrNoSelection", err)
	}
	if _, err := store.Select(ctx, info.PackageID); err != nil {
		t.Fatal(err)
	}
	pre, err := store.Precheck(ctx, "", "")
	if err != nil || pre.PackageID != info.PackageID {
		t.Fatalf("Precheck selected err=%v info=%+v", err, pre)
	}
	arcPath := DefaultStoreRoot + "/" + info.PackageID + shellExtension
	prePath, err := store.Precheck(ctx, "", arcPath)
	if err != nil || prePath.PackageID != info.PackageID {
		t.Fatalf("Precheck path err=%v info=%+v", err, prePath)
	}
}

// TestControlBuildIDDerivationAndSchemaVersion checks schema v2 binds
// control_build_id to the static shell identity and refuses the old
// build_id derivation and schema v1 with specific errors.
func TestControlBuildIDDerivationAndSchemaVersion(t *testing.T) {
	base := makeSyntheticBundleMembers(t, nil)
	if _, err := verifyMembers(base, VerifyOptions{}, ""); err != nil {
		t.Fatalf("schema v2 with static-shell derivation rejected: %v", err)
	}
	rewrite := func(mutate func(m map[string]any)) map[string][]byte {
		dec := json.NewDecoder(bytes.NewReader(base["manifest.json"]))
		dec.UseNumber()
		var m map[string]any
		if err := dec.Decode(&m); err != nil {
			t.Fatal(err)
		}
		delete(m, "package_id")
		mutate(m)
		raw, _ := json.Marshal(m)
		mv, err := parseStrictJSONObject(raw)
		if err != nil {
			t.Fatal(err)
		}
		mc, _ := canonicalJSON(mv, true)
		m["package_id"] = domainDigest("fes-hdmi-pr-shell-bundle-v1", mc)
		out := map[string][]byte{}
		for k, v := range base {
			out[k] = v
		}
		out["manifest.json"], _ = json.Marshal(m)
		return out
	}
	setControl := func(m map[string]any, id string) {
		m["control_build_id"] = id
		for _, p := range m["personas"].([]any) {
			p.(map[string]any)["selection"].(map[string]any)["control_build_id"] = id
		}
	}
	oldDerivation := func(m map[string]any) {
		setControl(m, domainDigest("fes-de25-hdmi-pr-control-v1", []byte(m["build_id"].(string)))[:32])
	}
	cases := []struct {
		name   string
		mutate func(map[string]any)
		want   string
	}{
		{"v2 with old build_id derivation", oldDerivation, "control_build_id differs from its static shell identity"},
		{"v1 with new derivation", func(m map[string]any) { m["format"] = 1 }, "format 1 is no longer accepted"},
		{"v1 with old derivation", func(m map[string]any) {
			m["format"] = 1
			delete(m, "static_shell")
			oldDerivation(m)
		}, "format 1 is no longer accepted"},
		{"missing static shell", func(m map[string]any) { delete(m, "static_shell") }, "static_shell keys differ"},
		{"static tools differ", func(m map[string]any) {
			m["static_shell"].(map[string]any)["tools"] = map[string]any{"quartus": "26.4"}
		}, "static_shell tools differ"},
		{"persona selection in static parameters", func(m map[string]any) {
			m["static_shell"].(map[string]any)["parameters"].(map[string]any)["personas"] = "idle"
		}, "static_shell parameter set differs"},
	}
	for _, tc := range cases {
		_, err := verifyMembers(rewrite(tc.mutate), VerifyOptions{}, "")
		if !errors.Is(err, ErrInvalidBundle) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want ErrInvalidBundle containing %q", tc.name, err, tc.want)
		}
	}
}

func TestFirmwareCooperationDeadlineAndReady(t *testing.T) {
	pr := newFakePrIO(strings.Repeat("0", 32))
	pr.status = cg.FesDe25PrControlStatusRunning
	io := &fakeBridgeIO{pr: pr, gpi: cg.FesComputerSignature, firmwareSize: 1024}
	now := time.Unix(1, 0)
	yields := 0
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io, Now: func() time.Time { return now }, Yield: func() { yields++ }})
	if err != nil {
		t.Fatal(err)
	}
	image := bytes.Repeat([]byte{0x42}, 1024)
	if err := gp.LoadFirmware(context.Background(), image); err != nil {
		t.Fatal(err)
	}
	if yields < 2 || !bytes.Equal(io.firmware, image) {
		t.Fatalf("yields=%d bytes=%d", yields, len(io.firmware))
	}
	io.commands = nil
	if err := gp.LoadFirmware(context.Background(), image); err != nil {
		t.Fatal(err)
	}
	for _, op := range io.commands {
		if op != cg.FesFirmwareUploadOpcodeInfo {
			t.Fatalf("ready endpoint sent opcode %d", op)
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := gp.LoadFirmware(ctx, image); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

// countingBridge measures host fake-MMIO operations, not hardware latency.
type countingBridge struct {
	*fakeBridgeIO
	reads, writes int
}

func (b *countingBridge) Read32(off uint32) (uint32, error) {
	b.reads++
	return b.fakeBridgeIO.Read32(off)
}
func (b *countingBridge) Write32(off, value uint32) error {
	b.writes++
	return b.fakeBridgeIO.Write32(off, value)
}

func TestFirmwareFullSizeBurstAndWatchdog(t *testing.T) {
	for _, kickErr := range []error{nil, errors.New("kick failed"), wdt.ErrNotRunning} {
		pr := newFakePrIO(strings.Repeat("0", 32))
		pr.status = cg.FesDe25PrControlStatusRunning
		io := &countingBridge{fakeBridgeIO: &fakeBridgeIO{pr: pr, gpi: cg.FesComputerSignature, firmwareSize: 196608}}
		kicks := 0
		yields := 0
		gp, err := NewBridgeGP(BridgeGPConfig{IO: io, Yield: func() { yields++ }})
		if err != nil {
			t.Fatal(err)
		}
		gp.kick = func() error { kicks++; return kickErr }
		image := make([]byte, 196608)
		for i := range image {
			image[i] = byte(i)
		}
		start := time.Now()
		if err := gp.LoadFirmware(context.Background(), image); err != nil {
			t.Fatal(err)
		}
		elapsed := time.Since(start)
		if !bytes.Equal(io.firmware, image) || kicks != len(image)/512 {
			t.Fatalf("bytes=%d kicks=%d", len(io.firmware), kicks)
		}
		if yields != len(image)/512 {
			t.Fatalf("unexpected per-word yield count %d", yields)
		}
		t.Logf("cooperative yields=%d, yields/data word=%.6f", yields, float64(yields)/float64(len(image)/2))
		ops := io.reads + io.writes
		perWord := float64(ops) / float64(len(image)/2)
		t.Logf("host fake timing=%s bytes/s=%.0f reads=%d writes=%d MMIO ops/data word=%.3f (old minimum 9)", elapsed, float64(len(image))/elapsed.Seconds(), io.reads, io.writes, perWord)
		if perWord >= 6.1 {
			t.Fatalf("too many MMIO ops per word: %.3f", perWord)
		}
	}
}

func TestFirmwareCancellationDuringUpload(t *testing.T) {
	pr := newFakePrIO(strings.Repeat("0", 32))
	pr.status = cg.FesDe25PrControlStatusRunning
	io := &fakeBridgeIO{pr: pr, gpi: cg.FesComputerSignature, firmwareSize: 4096}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io, Yield: cancel})
	if err != nil {
		t.Fatal(err)
	}
	err = gp.LoadFirmware(ctx, make([]byte, 4096))
	if !errors.Is(err, context.Canceled) || len(io.firmware) != 512 {
		t.Fatalf("err=%v uploaded=%d", err, len(io.firmware))
	}
	for _, op := range io.commands {
		if op == cg.FesFirmwareUploadOpcodeCommit {
			t.Fatal("committed cancelled upload")
		}
	}
}

func TestFirmwareCorruptionRejectedAtCommit(t *testing.T) {
	pr := newFakePrIO(strings.Repeat("0", 32))
	pr.status = cg.FesDe25PrControlStatusRunning
	io := &fakeBridgeIO{pr: pr, gpi: cg.FesComputerSignature, firmwareSize: 1024, corruptFirmware: true}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	if err := gp.LoadFirmware(context.Background(), make([]byte, 1024)); err == nil || io.firmwareReady {
		t.Fatalf("corruption accepted: %v", err)
	}
}
func TestFirmwareProgressMarkerThroughput(t *testing.T) {
	got := firmwareProgressMarker("ready", "atari_st", 196608, 196608, 2*time.Second)
	for _, field := range []string{"bytes=196608", "elapsed_ms=2000", "bytes_per_s=98304"} {
		if !strings.Contains(got, field) {
			t.Fatalf("marker %q missing %s", got, field)
		}
	}
}

type batchBridge struct {
	*countingBridge
	batches   int
	failAfter bool
}

func (b *batchBridge) WithFirmwareBatch(send func(BridgeMMIO) error) error {
	b.batches++
	if err := send(b.countingBridge); err != nil {
		return err
	}
	if b.failAfter {
		return errors.New("mapping changed after batch")
	}
	return nil
}
func TestFirmwareBatchGuard(t *testing.T) {
	for _, fail := range []bool{false, true} {
		pr := newFakePrIO(strings.Repeat("0", 32))
		pr.status = cg.FesDe25PrControlStatusRunning
		b := &batchBridge{countingBridge: &countingBridge{fakeBridgeIO: &fakeBridgeIO{pr: pr, gpi: cg.FesComputerSignature, firmwareSize: 196608}}, failAfter: fail}
		yields := 0
		gp, err := NewBridgeGP(BridgeGPConfig{IO: b, Yield: func() { yields++ }})
		if err != nil {
			t.Fatal(err)
		}
		err = gp.LoadFirmware(context.Background(), make([]byte, 196608))
		if fail {
			if err == nil || !gp.Poisoned() || b.batches != 1 {
				t.Fatalf("err=%v poisoned=%v batches=%d", err, gp.Poisoned(), b.batches)
			}
			continue
		}
		if err != nil || b.batches != 384 || yields != 384 {
			t.Fatalf("err=%v batches=%d yields=%d", err, b.batches, yields)
		}
		t.Logf("batches=%d yields=%d MMIO/data word=%.3f", b.batches, yields, float64(b.reads+b.writes)/98304)
	}
}

func TestBridgeGPInputAndValidation(t *testing.T) {
	pr := newFakePrIO(strings.Repeat("0", 32))
	pr.status = cg.FesDe25PrControlStatusRunning
	io := &fakeBridgeIO{pr: pr, gpi: cg.FesComputerSignature}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// KeyboardHID dirty-row delta + validation.
	var badRow [9]uint16
	badRow[0] = 0x1
	if err := gp.KeyboardHID(ctx, badRow); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected invalid row0 error, got %v", err)
	}
	var badMod [9]uint16
	badMod[8] = 0x100
	if err := gp.KeyboardHID(ctx, badMod); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected invalid mod error, got %v", err)
	}
	var r1 [9]uint16
	r1[1] = 0x0008 // usage 0x13 ('p')
	if err := gp.KeyboardHID(ctx, r1); err != nil {
		t.Fatal(err)
	}
	if len(io.exchanges) != 9 {
		t.Fatalf("initial KeyboardHID sent %d exchanges, want 9", len(io.exchanges))
	}
	io.exchanges = nil
	if err := gp.KeyboardHID(ctx, r1); err != nil {
		t.Fatal(err)
	}
	if len(io.exchanges) != 0 {
		t.Fatalf("unchanged KeyboardHID sent %d exchanges, want 0", len(io.exchanges))
	}
	r2 := r1
	r2[1] = 0
	if err := gp.KeyboardHID(ctx, r2); err != nil {
		t.Fatal(err)
	}
	if len(io.exchanges) != 1 || io.exchanges[0] != [3]uint32{cg.FesComputerOpcodeKeyboardHid, 1, 0} {
		t.Fatalf("delta KeyboardHID exchanges=%v", io.exchanges)
	}

	// ControllerButtons, ApplicationControllerButtons, SinglePadButtons, MouseRelative.
	io.exchanges = nil
	if err := gp.ControllerButtons(ctx, 2, 0); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected invalid port error, got %v", err)
	}
	if err := gp.ControllerButtons(ctx, 0, 0x0105); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected invalid computer buttons error, got %v", err)
	}
	if err := gp.ControllerButtons(ctx, 0, 0x0055); err != nil {
		t.Fatal(err)
	}
	if err := gp.ApplicationControllerButtons(ctx, 1, 0x55); err != nil {
		t.Fatal(err)
	}
	if err := gp.SinglePadButtons(ctx, 0x03ff); err != nil {
		t.Fatal(err)
	}
	if err := gp.MouseRelative(ctx, -2, 3, 1); err != nil {
		t.Fatal(err)
	}
	if err := gp.MouseRelative(ctx, 0, 0, 0x4); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("expected invalid mouse button error, got %v", err)
	}
	want := [][3]uint32{
		{cg.FesComputerOpcodeControllerButtons, 0, 0x0055},
		{rag.FesApplicationOpcodeControllerButtons, 1, 0x55},
		{rag.FesGpOpcodeButtons, 0, 0x00ff},
		{cg.FesComputerOpcodeMouseRelative, 1, uint32(uint16(uint8(0xfe)) | uint16(3)<<8)},
	}
	if len(io.exchanges) != len(want) {
		t.Fatalf("got %d exchanges %v, want %v", len(io.exchanges), io.exchanges, want)
	}
	for i := range want {
		if io.exchanges[i] != want[i] {
			t.Fatalf("exchange[%d] = %v, want %v", i, io.exchanges[i], want[i])
		}
	}

	// KeyboardEvents + ServiceKeyboard.
	io.exchanges = nil
	var evRows [9]uint16
	evRows[1] = 0x0008 // usage 0x13 ('p')
	if err := gp.KeyboardEvents(ctx, evRows); err != nil {
		t.Fatal(err)
	}
	if len(io.exchanges) != 1 || io.exchanges[0] != [3]uint32{cg.FesComputerOpcodeKeyboardEvent, 0x13, cg.FesComputerKeyboardEventPress} {
		t.Fatalf("KeyboardEvents press exchanges=%v", io.exchanges)
	}
	if pending, err := gp.ServiceKeyboard(ctx); err != nil || pending {
		t.Fatalf("ServiceKeyboard=(%t,%v), want (false,nil)", pending, err)
	}
}

func TestSessionInputRoutingAndNeutralize(t *testing.T) {
	pr := newFakePrIO(strings.Repeat("0", 32))
	pr.status = cg.FesDe25PrControlStatusRunning
	io := &fakeBridgeIO{pr: pr, gpi: cg.FesComputerSignature}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: io, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()

	// Test fes.computer with keyboard.hid + gamepad.ports + mouse.relative.
	sess := &Session{
		gp:             gp,
		active:         true,
		coreRunning:    true,
		hasDescriptor:  true,
		observedCaps32: cg.FesComputerCapabilityKeyboardHid | cg.FesComputerCapabilityGamepadPorts | cg.FesComputerCapabilityMouseRelative,
	}
	sess.activeDesc.ABI.ID = cg.FesComputerABIID
	if abi, caps, ok := sess.ActiveCaps(); !ok || abi != cg.FesComputerABIID || caps != sess.observedCaps32 {
		t.Fatalf("ActiveCaps=(%q,%#x,%t)", abi, caps, ok)
	}
	var rows [9]uint16
	rows[1] = 0x0008
	if err := sess.Keyboard(ctx, rows); err != nil {
		t.Fatal(err)
	}
	if err := sess.ControllerButtons(ctx, 0, 0x01); err != nil {
		t.Fatal(err)
	}
	if err := sess.MouseRelative(ctx, 4, -4, 2); err != nil {
		t.Fatal(err)
	}
	io.exchanges = nil
	if err := sess.NeutralizeInput(ctx); err != nil {
		t.Fatal(err)
	}
	// Expect 1 changed keyboard row + 2 controller ports + 1 mouse neutral = 4 exchanges.
	if len(io.exchanges) != 4 {
		t.Fatalf("computer NeutralizeInput exchanges=%v, want 4", io.exchanges)
	}

	// Test fes.application single-pad and fes.simple-computer neutralize.
	sess.activeDesc.ABI.ID = rag.FesApplicationABIID
	sess.observedCaps32 = rag.FesApplicationCapabilityGamepad
	io.exchanges = nil
	if err := sess.ControllerButtons(ctx, 0, 0x11); err != nil {
		t.Fatal(err)
	}
	if err := sess.ControllerButtons(ctx, 1, 0x11); err != nil {
		t.Fatal(err)
	}
	if len(io.exchanges) != 1 || io.exchanges[0] != [3]uint32{rag.FesGpOpcodeButtons, 0, 0x11} {
		t.Fatalf("application single-pad exchanges=%v", io.exchanges)
	}

	sess.activeDesc.ABI.ID = rag.FesSimpleComputerABIID
	sess.observedCaps32 = rag.FesSimpleComputerCapabilityKeyboard
	io.exchanges = nil
	if err := sess.NeutralizeInput(ctx); err != nil {
		t.Fatal(err)
	}
	if len(io.exchanges) != int(rag.FesSimpleComputerKeyboardRowCount) {
		t.Fatalf("simple-computer NeutralizeInput count=%d, want 8", len(io.exchanges))
	}
	for i, ex := range io.exchanges {
		if ex != [3]uint32{rag.FesSimpleComputerOpcodeKeyboard, uint32(i), rag.FesSimpleComputerKeyboardNeutralRow} {
			t.Fatalf("simple-computer neutral[%d]=%v", i, ex)
		}
	}
}

func TestBundleManifestCaptureValidation(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	updateManifestPersona := func(members map[string][]byte, id string, key string, val any) {
		t.Helper()
		var man map[string]any
		if err := json.Unmarshal(members["manifest.json"], &man); err != nil {
			t.Fatal(err)
		}
		personas := man["personas"].([]any)
		for _, entry := range personas {
			m := entry.(map[string]any)
			if m["id"] == id {
				m[key] = val
			}
		}
		delete(man, "package_id")
		rawNoPkg, _ := json.Marshal(man)
		mv, err := parseStrictJSONObject(rawNoPkg)
		if err != nil {
			t.Fatal(err)
		}
		mc, err := canonicalJSON(mv, true)
		if err != nil {
			t.Fatal(err)
		}
		man["package_id"] = domainDigest("fes-hdmi-pr-shell-bundle-v1", mc)
		manRaw, _ := json.Marshal(man)
		members["manifest.json"] = manRaw
		delete(members, "manifest.sig")
		delete(members, "signature.json")
	}
	verifyMembers := func(members map[string][]byte) (*Bundle, error) {
		digests := make(map[string]memberDigest, len(members))
		for k, v := range members {
			digests[k] = memberDigest{
				size:   uint64(len(v)),
				sha256: sha256Hex(v),
				data:   v,
			}
		}
		return verifyMemberMap(digests, VerifyOptions{}, "test", true)
	}

	// Valid de25-native and pc386-native capture fields.
	members := makeSyntheticBundleMembers(t, priv)
	updateManifestPersona(members, "zx81", "capture", "de25-native")
	updateManifestPersona(members, "486sx", "capture", "pc386-native")
	bundle, err := verifyMembers(members)
	if err != nil {
		t.Fatalf("expected valid capture manifest, got: %v", err)
	}
	zx, ok := bundle.FindPersona("zx81")
	if !ok || zx.Capture != "de25-native" {
		t.Fatalf("zx81 capture = %q (ok=%t), want de25-native", zx.Capture, ok)
	}
	sx, ok := bundle.FindPersona("486sx")
	if !ok || sx.Capture != "pc386-native" {
		t.Fatalf("486sx capture = %q (ok=%t), want pc386-native", sx.Capture, ok)
	}

	// Unknown capture value rejected.
	members = makeSyntheticBundleMembers(t, priv)
	updateManifestPersona(members, "zx81", "capture", "bogus")
	if _, err := verifyMembers(members); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("expected ErrInvalidBundle for bogus capture, got %v", err)
	}

	// Non-string capture value rejected.
	members = makeSyntheticBundleMembers(t, priv)
	updateManifestPersona(members, "zx81", "capture", 123)
	if _, err := verifyMembers(members); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("expected ErrInvalidBundle for non-string capture, got %v", err)
	}

	// Idle persona declaring capture rejected.
	members = makeSyntheticBundleMembers(t, priv)
	updateManifestPersona(members, "idle", "capture", "de25-native")
	if _, err := verifyMembers(members); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("expected ErrInvalidBundle for idle capture, got %v", err)
	}
}

func TestDiscoverPersonaCaptureAcrossABIs(t *testing.T) {
	ctx := context.Background()
	hasIface := func(ifaces []corepackage.Interface, id string, maj, min int64, req bool) bool {
		for _, it := range ifaces {
			if it.ID == id && it.Major == maj && it.Minor == min && it.Required == req {
				return true
			}
		}
		return false
	}

	cases := []struct {
		name      string
		abiTag    uint16
		caps      uint32
		capture   string
		window    bool
		wantErr   bool
		wantCapID string
		wantDDR   bool
	}{
		{
			name:      "computer de25-native",
			abiTag:    uint16(cg.FesComputerABITag),
			caps:      cg.FesComputerCapabilityMemoryHpsDdr | cg.FesComputerCapabilityKeyboardHid,
			capture:   "de25-native",
			window:    true,
			wantCapID: "fes.capture.de25-native",
			wantDDR:   true,
		},
		{
			name:      "computer pc386-native",
			abiTag:    uint16(cg.FesComputerABITag),
			caps:      cg.FesComputerCapabilityMemoryHpsDdr | cg.FesComputerCapabilityPc386Machine,
			capture:   "pc386-native",
			window:    true,
			wantCapID: "fes.capture.pc386-native",
			wantDDR:   true,
		},
		{
			name:    "computer pc386-native missing machine cap",
			abiTag:  uint16(cg.FesComputerABITag),
			caps:    cg.FesComputerCapabilityMemoryHpsDdr,
			capture: "pc386-native",
			window:  true,
			wantErr: true,
		},
		{
			name:    "computer capture without window open",
			abiTag:  uint16(cg.FesComputerABITag),
			caps:    cg.FesComputerCapabilityMemoryHpsDdr,
			capture: "de25-native",
			window:  false,
			wantErr: true,
		},
		{
			name:    "computer capture missing hps-ddr cap",
			abiTag:  uint16(cg.FesComputerABITag),
			caps:    cg.FesComputerCapabilityKeyboardHid,
			capture: "de25-native",
			window:  true,
			wantErr: true,
		},
		{
			name:      "application de25-native",
			abiTag:    uint16(rag.FesApplicationABITag),
			caps:      rag.FesApplicationCapabilityMemoryHpsDdr | rag.FesApplicationCapabilityGamepad,
			capture:   "de25-native",
			window:    true,
			wantCapID: "fes.capture.de25-native",
			wantDDR:   true,
		},
		{
			name:      "simple-computer de25-native",
			abiTag:    uint16(rag.FesSimpleComputerABITag),
			caps:      rag.FesSimpleComputerCapabilityMemoryHpsDdr | rag.FesSimpleComputerCapabilityKeyboard,
			capture:   "de25-native",
			window:    true,
			wantCapID: "fes.capture.de25-native",
			wantDDR:   true,
		},
		{
			name:      "simple-game de25-native synthesizes hps-ddr",
			abiTag:    uint16(rag.FesGpABITag),
			caps:      rag.FesGpCapabilityGamepad,
			capture:   "de25-native",
			window:    true,
			wantCapID: "fes.capture.de25-native",
			wantDDR:   true,
		},
		{
			name:    "legacy computer omits capture and session-display",
			abiTag:  uint16(cg.FesComputerABITag),
			caps:    cg.FesComputerCapabilityVideoFixed720p60 | cg.FesComputerCapabilityKeyboardHid,
			capture: "",
			window:  false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := Persona{
				ID:         "core",
				CoreID:     "fes.zx81",
				File:       "persona_core.rbf",
				SHA256:     strings.Repeat("1", 64),
				Size:       16,
				HardwareID: 0xc0030002,
				Capture:    tc.capture,
			}
			pr := newFakePrIO(hex32(p.HardwareID))
			pr.status = cg.FesDe25PrControlStatusReady | cg.FesDe25PrControlStatusRunning
			io := &fakeBridgeIO{
				pr:      pr,
				gpi:     cg.FesComputerSignature,
				abiTag:  tc.abiTag,
				caps:    tc.caps,
				persona: p.HardwareID,
			}
			gp, err := NewBridgeGP(BridgeGPConfig{IO: io, Yield: func() {}})
			if err != nil {
				t.Fatal(err)
			}
			desc, _, err := DiscoverPersona(ctx, gp, p, tc.window)
			if tc.wantErr {
				if err == nil {
					t.Fatal("expected error, got nil")
				}
				return
			}
			if err != nil {
				t.Fatalf("DiscoverPersona: %v", err)
			}
			if tc.capture == "" {
				if DescriptorHasRawCapture(desc) {
					t.Fatalf("unexpected raw capture on legacy descriptor: %+v", desc.Interfaces)
				}
				if hasIface(desc.Interfaces, "fes.video.session-display", 1, 0, true) {
					t.Fatalf("unexpected session-display on legacy descriptor: %+v", desc.Interfaces)
				}
				return
			}
			if !DescriptorHasRawCapture(desc) {
				t.Fatalf("DescriptorHasRawCapture=false, interfaces=%+v", desc.Interfaces)
			}
			if !hasIface(desc.Interfaces, tc.wantCapID, 1, 0, false) {
				t.Fatalf("missing %s in %+v", tc.wantCapID, desc.Interfaces)
			}
			if !hasIface(desc.Interfaces, "fes.fabric.de25-hps-window", 1, 0, true) {
				t.Fatalf("missing fes.fabric.de25-hps-window in %+v", desc.Interfaces)
			}
			if !hasIface(desc.Interfaces, "fes.fabric.de25-scanout", 1, 3, true) {
				t.Fatalf("missing fes.fabric.de25-scanout 1.3 in %+v", desc.Interfaces)
			}
			if !hasIface(desc.Interfaces, "fes.video.session-display", 1, 0, true) {
				t.Fatalf("missing fes.video.session-display in %+v", desc.Interfaces)
			}
			if tc.wantDDR && !hasIface(desc.Interfaces, "fes.memory.hps-ddr", 1, 0, true) {
				t.Fatalf("missing fes.memory.hps-ddr in %+v", desc.Interfaces)
			}
		})
	}
}

func TestSwitchPersonaAutoOpensWindowForCaptureAndExposesBackends(t *testing.T) {
	ctx := context.Background()
	_, priv, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	members := makeSyntheticBundleMembers(t, priv)
	var man map[string]any
	if err := json.Unmarshal(members["manifest.json"], &man); err != nil {
		t.Fatal(err)
	}
	for _, entry := range man["personas"].([]any) {
		m := entry.(map[string]any)
		if m["id"] == "zx81" {
			m["capture"] = "de25-native"
		}
	}
	delete(man, "package_id")
	rawNoPkg, _ := json.Marshal(man)
	mv, err := parseStrictJSONObject(rawNoPkg)
	if err != nil {
		t.Fatal(err)
	}
	mc, err := canonicalJSON(mv, true)
	if err != nil {
		t.Fatal(err)
	}
	man["package_id"] = domainDigest("fes-hdmi-pr-shell-bundle-v1", mc)
	manRaw, _ := json.Marshal(man)
	members["manifest.json"] = manRaw
	delete(members, "manifest.sig")
	delete(members, "signature.json")

	digests := make(map[string]memberDigest, len(members))
	for k, v := range members {
		digests[k] = memberDigest{size: uint64(len(v)), sha256: sha256Hex(v), data: v}
	}
	bundle, err := verifyMemberMap(digests, VerifyOptions{}, "test", true)
	if err != nil {
		t.Fatal(err)
	}

	prIO := newFakePrIO(bundle.ControlBuildID)
	prCtrl, err := NewController(ControllerConfig{IO: prIO, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	bIO := &fakeBridgeIO{
		pr:      prIO,
		gpi:     cg.FesComputerSignature,
		persona: 0xc0030002,
		caps:    cg.FesComputerCapabilityMemoryHpsDdr | cg.FesComputerCapabilityKeyboardHid,
	}
	gp, err := NewBridgeGP(BridgeGPConfig{IO: bIO, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	hw := &fakeSessionHardware{pr: prIO, bridge: bIO}
	sess, err := NewSession(SessionConfig{
		FPGA:      hw,
		PRControl: prCtrl,
		Scanout:   hw,
		HPSWindow: hw,
		GP:        gp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := sess.Start(ctx, bundle); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := sess.CpuHdmiBackends(); ok {
		t.Fatal("CpuHdmiBackends must be false while idle")
	}
	// Pass requiresHPSWindow=false; Target.Capture="de25-native" must auto-open it.
	// Override caps after ProgramPersona runs via a small wrapper? Instead check
	// via hw directly using a capture-aware fake FPGA below.
	hw.bridge.persona = 0xc0030002
	var capFPGA captureFakeFPGA
	capFPGA.fakeSessionHardware = hw
	sess.fpga = &capFPGA
	st, err := sess.SwitchPersonaWithFirmware(ctx, "zx81", false, nil)
	if err != nil {
		t.Fatalf("SwitchPersonaWithFirmware(zx81): %v", err)
	}
	if !st.WindowOpen || !hw.IsOpen() {
		t.Fatalf("expected HPS window auto-opened for capture persona, st=%+v winOpen=%t", st, hw.IsOpen())
	}
	gotScan, gotWin, ok := sess.CpuHdmiBackends()
	if !ok || gotScan != hw || gotWin != hw {
		t.Fatalf("CpuHdmiBackends = (%v, %v, %t)", gotScan, gotWin, ok)
	}
	if _, err := sess.StopToIdle(ctx); err != nil {
		t.Fatal(err)
	}
	if _, _, ok := sess.CpuHdmiBackends(); ok {
		t.Fatal("CpuHdmiBackends must be false after StopToIdle")
	}
}

type captureFakeFPGA struct {
	*fakeSessionHardware
}

func (c *captureFakeFPGA) ProgramPersona(_ context.Context, p Persona) error {
	c.partialLoads++
	c.bridge.persona = p.HardwareID
	c.bridge.caps = cg.FesComputerCapabilityMemoryHpsDdr | cg.FesComputerCapabilityKeyboardHid
	return nil
}
