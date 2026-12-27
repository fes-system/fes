// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"archive/tar"
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	stdimage "image"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/agentapi"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/cpuhdmi"
	"github.com/fes-system/fes/platform/embedded/fesos/input/usbhub"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	"github.com/fes-system/fes/platform/embedded/fesos/usb"
	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/protocol"
	"github.com/fes-system/fes/sources/software/ui/tenfoot"
)

type prShellMemFS struct {
	mu    sync.Mutex
	files map[string][]byte
	dirs  map[string]struct{}
}

func newPrShellMemFS() *prShellMemFS {
	return &prShellMemFS{
		files: make(map[string][]byte),
		dirs:  map[string]struct{}{".": {}},
	}
}

type prShellMemInfo struct {
	name string
	size int64
	dir  bool
}

func (i prShellMemInfo) Name() string               { return i.name }
func (i prShellMemInfo) Size() int64                { return i.size }
func (i prShellMemInfo) Mode() fs.FileMode          { return 0o444 }
func (i prShellMemInfo) ModTime() time.Time         { return time.Time{} }
func (i prShellMemInfo) IsDir() bool                { return i.dir }
func (i prShellMemInfo) Sys() any                   { return nil }
func (i prShellMemInfo) Type() fs.FileMode          { return 0 }
func (i prShellMemInfo) Info() (fs.FileInfo, error) { return i, nil }

type prShellMemFile struct {
	*bytes.Reader
	name string
	size int64
}

func (f *prShellMemFile) Stat() (fs.FileInfo, error) {
	return prShellMemInfo{name: f.name, size: f.size}, nil
}
func (f *prShellMemFile) Close() error { return nil }

func (m *prShellMemFS) Open(name string) (fs.File, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cleaned := path.Clean(name)
	data, ok := m.files[cleaned]
	if !ok {
		return nil, fs.ErrNotExist
	}
	return &prShellMemFile{Reader: bytes.NewReader(data), name: path.Base(cleaned), size: int64(len(data))}, nil
}

func (m *prShellMemFS) CreateFile(_ context.Context, name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cleaned := path.Clean(name)
	if _, ok := m.files[cleaned]; ok {
		return fs.ErrExist
	}
	m.files[cleaned] = append([]byte(nil), data...)
	return nil
}

func (m *prShellMemFS) ReplaceFile(_ context.Context, name string, data []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.files[path.Clean(name)] = append([]byte(nil), data...)
	return nil
}

func (m *prShellMemFS) RemoveFile(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	cleaned := path.Clean(name)
	if _, ok := m.files[cleaned]; !ok {
		return fs.ErrNotExist
	}
	delete(m.files, cleaned)
	return nil
}

func (m *prShellMemFS) MkdirAll(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.dirs[path.Clean(name)] = struct{}{}
	return nil
}

func (m *prShellMemFS) ReadDir(name string) ([]fs.DirEntry, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	cleaned := path.Clean(name)
	if _, ok := m.dirs[cleaned]; !ok {
		return nil, fs.ErrNotExist
	}
	prefix := cleaned + "/"
	var out []fs.DirEntry
	for k, v := range m.files {
		if strings.HasPrefix(k, prefix) && !strings.ContainsRune(strings.TrimPrefix(k, prefix), '/') {
			out = append(out, prShellMemInfo{name: strings.TrimPrefix(k, prefix), size: int64(len(v))})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name() < out[j].Name() })
	return out, nil
}

func (m *prShellMemFS) FreeBytes() (int64, error) { return 64 << 20, nil }

func buildTestFHShellArchive(t *testing.T, shellBytes []byte) []byte {
	t.Helper()
	idleBytes := bytes.Repeat([]byte{0x11, 0x22, 0x33, 0x44}, 64)
	zxBytes := bytes.Repeat([]byte{0x55, 0x66, 0x77, 0x88}, 64)
	sxBytes := bytes.Repeat([]byte{0x99, 0xaa, 0xbb, 0xcc}, 64)
	stBytes := bytes.Repeat([]byte{0xdd, 0xee, 0xff, 0x00}, 64)
	shaHex := func(b []byte) string {
		s := sha256.Sum256(b)
		return hex.EncodeToString(s[:])
	}
	domHex := func(domain string, data []byte) string {
		h := sha256.New()
		h.Write([]byte(domain))
		h.Write([]byte{0})
		h.Write(data)
		return hex.EncodeToString(h.Sum(nil))
	}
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
	recordParams := map[string]any{"identity_policy": "design-v1", "personas": "idle,zx81,486sx,atari_st"}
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
	recStr := `{"format":2,"parameters":` + paramsJSON + `,"source_inputs":` + srcJSON + `,"tools":` + toolsJSON + `}` + "\n"
	recHash := shaHex([]byte(recStr))
	desStr := `{"format":2,"parameters":` + paramsJSON + `,"source_inputs":` + srcJSON + `}`
	desHash := domHex("fes-design-v1", []byte(desStr))
	buildID := desHash[:32]
	ctrlBuildID, err := prshell.ControlBuildIDForStaticShell(staticShellRaw)
	if err != nil {
		t.Fatal(err)
	}
	biFull := `{"format":2,"identities":{"design":"` + desHash + `","record":"` + recHash + `"},"parameters":` + paramsJSON + `,"source_inputs":` + srcJSON + `,"tools":` + toolsJSON + `}`
	biSHA := shaHex([]byte(biFull))
	shellSHA := shaHex(shellBytes)
	pofHash := strings.Repeat("a", 64)
	rootQDB := strings.Repeat("b", 64)
	const expIfaceSHA = "72198f9f9e2b86c4d4c53b582275c1a29f9457d3f63d8f593611642493045209"
	const expClockResetSHA = "b3c7fb4298eef9ea81ed983633dd4eb527fb55423d73d0d605f24129c774ccc6"

	mkSel := func(b []byte, id uint32) map[string]any {
		return map[string]any{
			"base_sha256":        shellSHA,
			"clock_reset_sha256": expClockResetSHA,
			"control_build_id":   ctrlBuildID,
			"hardware_id":        id,
			"interface_sha256":   expIfaceSHA,
			"persona_sha256":     shaHex(b),
			"pof0_hash":          pofHash,
			"root_qdb_sha256":    rootQDB,
		}
	}
	manObj := map[string]any{
		"board":              "de25-nano",
		"build_id":           buildID,
		"build_inputs":       map[string]any{"file": "build-inputs.json", "sha256": biSHA},
		"clock_reset_sha256": expClockResetSHA,
		"contract":           "de25-hdmi-pr-shell-v1",
		"control_build_id":   ctrlBuildID,
		"csr_offsets": map[string]any{
			"fes_pr_bridge_computer": "0x10300",
			"fes_pr_bridge_win_ctrl": "0x10400",
			"fes_pr_control":         "0x10700",
		},
		"device":           "A5EB013BB23BE4SCS",
		"format":           2,
		"interface_sha256": expIfaceSHA,
		"kind":             "de25-hdmi-pr-shell-bundle",
		"personas": []any{
			map[string]any{"id": "idle", "core_id": "fes.menu", "file": "persona_idle.rbf", "sha256": shaHex(idleBytes), "size": len(idleBytes), "hardware_id": prshell.IdlePersonaID, "selection": mkSel(idleBytes, prshell.IdlePersonaID)},
			map[string]any{"id": "zx81", "core_id": "fes.zx81", "file": "persona_zx81.rbf", "sha256": shaHex(zxBytes), "size": len(zxBytes), "hardware_id": uint32(0xc0030002), "selection": mkSel(zxBytes, 0xc0030002)},
			map[string]any{"id": "486sx", "core_id": "fes.pc386", "file": "persona_486sx.rbf", "sha256": shaHex(sxBytes), "size": len(sxBytes), "hardware_id": uint32(0xc0030003), "selection": mkSel(sxBytes, 0xc0030003)},
			map[string]any{"id": "atari_st", "core_id": "fes.atari-st", "file": "persona_atari_st.rbf", "sha256": shaHex(stBytes), "size": len(stBytes), "hardware_id": uint32(0xc0030009), "selection": mkSel(stBytes, 0xc0030009)},
		},
		"pof0":                map[string]any{"region_id": "0x01000000", "hash": pofHash},
		"programming_profile": "de25-linux-computer-v1",
		"root_qdb_sha256":     rootQDB,
		"shell":               map[string]any{"file": "shell.core.rbf", "sha256": shellSHA, "size": len(shellBytes)},
		"static_shell":        staticShellObj,
	}
	canon, err := canonicalProgramRecord(manObj)
	if err != nil {
		t.Fatal(err)
	}
	pkgID := domHex("fes-hdmi-pr-shell-bundle-v1", bytes.TrimSpace(canon))
	manObj["package_id"] = pkgID
	manRaw, _ := json.Marshal(manObj)

	mkRev := func(persona bool) map[string]any {
		r := map[string]any{
			"pof0":              map[string]any{"region_id": "0x01000000", "hash": pofHash},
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
	tsRaw, _ := json.Marshal(map[string]any{
		"contract":                 "de25-hdmi-pr-shell-v1",
		"format":                   1,
		"package_timing_admission": true,
		"pof0":                     map[string]any{"region_id": "0x01000000", "hash": pofHash},
		"revisions": map[string]any{
			"pr_base_b2":          mkRev(false),
			"persona_idle_b2":     mkRev(true),
			"persona_zx81_b2":     mkRev(true),
			"persona_486sx_b2":    mkRev(true),
			"persona_atari_st_b2": mkRev(true),
		},
	})

	members := map[string][]byte{
		"build-inputs.json":    []byte(biFull),
		"manifest.json":        manRaw,
		"timing-signoff.json":  tsRaw,
		"shell.core.rbf":       shellBytes,
		"persona_idle.rbf":     idleBytes,
		"persona_zx81.rbf":     zxBytes,
		"persona_486sx.rbf":    sxBytes,
		"persona_atari_st.rbf": stBytes,
	}
	names := make([]string, 0, len(members))
	for k := range members {
		names = append(names, k)
	}
	sort.Strings(names)
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, n := range names {
		data := members[n]
		if err := tw.WriteHeader(&tar.Header{Name: n, Size: int64(len(data)), Mode: 0o444}); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

type fakePRShellHardware struct {
	mu          sync.Mutex
	s           *ProgramService
	progStatic  func(context.Context, []byte, [4]uint32) (uint64, uint64, error)
	relStatic   func(context.Context) error
	buildWords  [4]uint32
	ctrlStatus  uint32
	ctrlSeq     uint32
	ctrlPersona uint32
	gpCaps      uint32
	personaCaps uint32
	gpGpo       uint32
	gpGpi       uint32
	scanoutOn   bool
	winOpen     bool
	zeroed      int
	staticLoads int
	swaps       int
	releases    int
	gpExchanges [][3]uint32
}

type fakePRCtrlIO struct{ hw *fakePRShellHardware }

func (io fakePRCtrlIO) Read32(off uint32) (uint32, error) {
	io.hw.mu.Lock()
	defer io.hw.mu.Unlock()
	switch off {
	case cg.FesDe25PrControlIdOffset:
		return cg.FesDe25PrControlIdentity, nil
	case cg.FesDe25PrControlVersionOffset:
		return cg.FesDe25PrControlVersion, nil
	case cg.FesDe25PrControlStatusOffset:
		return io.hw.ctrlStatus, nil
	case cg.FesDe25PrControlCompletedSeqOffset:
		return io.hw.ctrlSeq, nil
	case cg.FesDe25PrControlPersonaIdOffset:
		return io.hw.ctrlPersona, nil
	case cg.FesDe25PrControlBuildId0Offset:
		return io.hw.buildWords[3], nil
	case cg.FesDe25PrControlBuildId1Offset:
		return io.hw.buildWords[2], nil
	case cg.FesDe25PrControlBuildId2Offset:
		return io.hw.buildWords[1], nil
	case cg.FesDe25PrControlBuildId3Offset:
		return io.hw.buildWords[0], nil
	case cg.FesDe25PrControlTimeoutCyclesOffset:
		return cg.FesDe25PrControlTimeoutCycles, nil
	default:
		return 0, nil
	}
}

func (io fakePRCtrlIO) Write32(off, val uint32) error {
	if off != cg.FesDe25PrControlCommandOffset {
		return nil
	}
	io.hw.mu.Lock()
	defer io.hw.mu.Unlock()
	op := val >> cg.FesDe25PrControlCommandShift
	seq := val & cg.FesDe25PrControlSequenceMask
	switch op {
	case cg.FesDe25PrControlCommandFreeze:
		io.hw.ctrlStatus = cg.FesDe25PrControlStatusReady | cg.FesDe25PrControlStatusFrozen
		io.hw.ctrlSeq = seq
	case cg.FesDe25PrControlCommandResume:
		io.hw.ctrlStatus = cg.FesDe25PrControlStatusReady | cg.FesDe25PrControlStatusRunning
		io.hw.ctrlSeq = seq
	}
	return nil
}

type fakePRBridgeIO struct{ hw *fakePRShellHardware }

func (io fakePRBridgeIO) Read32(off uint32) (uint32, error) {
	io.hw.mu.Lock()
	defer io.hw.mu.Unlock()
	switch off {
	case 0x00:
		return io.hw.gpGpo, nil
	case 0x04:
		return io.hw.gpGpi, nil
	case 0x08:
		v := uint32(0x4)
		if io.hw.ctrlStatus&cg.FesDe25PrControlStatusFrozen == 0 {
			v |= 0x1
		}
		if io.hw.winOpen {
			v |= 0x2
		}
		return v, nil
	default:
		return 0, nil
	}
}

func (io fakePRBridgeIO) Write32(off, val uint32) error {
	if off != 0x00 {
		return errors.New("unexpected bridge offset")
	}
	io.hw.mu.Lock()
	defer io.hw.mu.Unlock()
	io.hw.gpGpo = val
	req := val & cg.FesComputerRequestMask
	opcode := (val & cg.FesComputerOpcodeMask) >> 24
	index := (val & cg.FesComputerIndexMask) >> 16
	var ackMask uint32
	if req != 0 {
		ackMask = cg.FesComputerAckMask
	}
	var resp uint16
	var gpError uint32
	switch opcode {
	case cg.FesFirmwareUploadOpcodeInfo:
		if io.hw.ctrlPersona == 0xc0030009 {
			switch index {
			case cg.FesFirmwareUploadInfoBytesHigh, cg.FesFirmwareUploadInfoReceivedHigh:
				resp = 3
			case cg.FesFirmwareUploadInfoState:
				resp = uint16(cg.FesFirmwareUploadStateReady)
			}
		} else {
			gpError = cg.FesComputerErrorMask
			resp = uint16(cg.FesComputerErrorInvalidOpcode)
		}
	case cg.FesComputerOpcodeIdentity:
		bhex := make([]byte, 16)
		p := io.hw.ctrlPersona
		raw, _ := hex.DecodeString(strings.Repeat("0", 24) + hex.EncodeToString([]byte{byte(p >> 24), byte(p >> 16), byte(p >> 8), byte(p)}))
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
			resp = uint16(cg.FesComputerABITag)
		case cg.FesComputerIdentityAbiMajorIndex:
			resp = uint16(cg.FesComputerABIMajor)
		case cg.FesComputerIdentityAbiMinorIndex:
			resp = uint16(cg.FesComputerABIMinor)
		case cg.FesComputerIdentityCapabilitiesIndex:
			resp = uint16(io.hw.gpCaps)
		case cg.FesComputerIdentityCapabilitiesHighIndex:
			resp = uint16(io.hw.gpCaps >> 16)
		default:
			if idx := int(index) - int(cg.FesComputerIdentityBuildIDStartIndex); idx >= 0 && idx < 8 {
				resp = uint16(bhex[idx*2]) | uint16(bhex[idx*2+1])<<8
			}
		}
	case cg.FesComputerOpcodeExecution:
		resp = 0
	case cg.FesComputerOpcodeKeyboardHid, cg.FesComputerOpcodeControllerButtons, cg.FesComputerOpcodeMouseRelative:
		io.hw.gpExchanges = append(io.hw.gpExchanges, [3]uint32{opcode, index, uint32(val & cg.FesComputerArgumentMask)})
		resp = 0
	}
	io.hw.gpGpi = cg.FesComputerSignature | ackMask | gpError | uint32(resp)
	return nil
}

type fakePRFPGA struct{ hw *fakePRShellHardware }

func (f fakePRFPGA) ProgramStaticShell(ctx context.Context, shell []byte, buildWords [4]uint32) error {
	if _, _, err := f.hw.progStatic(ctx, shell, buildWords); err != nil {
		return err
	}
	f.hw.mu.Lock()
	defer f.hw.mu.Unlock()
	f.hw.staticLoads++
	f.hw.buildWords = buildWords
	f.hw.ctrlStatus = cg.FesDe25PrControlStatusReady | cg.FesDe25PrControlStatusFrozen
	f.hw.ctrlSeq = 0
	f.hw.ctrlPersona = 0
	f.hw.gpGpi = cg.FesComputerSignature
	return nil
}

func (f fakePRFPGA) ProgramPersona(_ context.Context, p prshell.Persona) error {
	f.hw.mu.Lock()
	defer f.hw.mu.Unlock()
	f.hw.swaps++
	f.hw.ctrlPersona = p.HardwareID
	if p.HardwareID == 0xc0030003 {
		f.hw.gpCaps = cg.FesComputerCapabilityMemoryHpsDdr | cg.FesComputerCapabilityPc386Machine
	} else if f.hw.personaCaps != 0 {
		f.hw.gpCaps = f.hw.personaCaps
	} else {
		f.hw.gpCaps = cg.FesComputerCapabilityVideoFixed720p60 | cg.FesComputerCapabilityKeyboardHid
	}
	return nil
}

func (f fakePRFPGA) ReleaseConfiguration(ctx context.Context) error {
	f.hw.mu.Lock()
	f.hw.releases++
	f.hw.mu.Unlock()
	return f.hw.relStatic(ctx)
}

type fakePRScanout struct{ hw *fakePRShellHardware }

func (s fakePRScanout) Start(context.Context, [4]uint32) error {
	s.hw.mu.Lock()
	s.hw.scanoutOn = true
	s.hw.mu.Unlock()
	return nil
}
func (s fakePRScanout) PollScanout(context.Context) (scanout.SessionScanoutInfo, error) {
	s.hw.mu.Lock()
	on := s.hw.scanoutOn
	s.hw.mu.Unlock()
	return scanout.SessionScanoutInfo{Configured: on, Enabled: on}, nil
}
func (s fakePRScanout) PublishSlot(context.Context, uint8) (scanout.SessionScanoutInfo, error) {
	s.hw.mu.Lock()
	on := s.hw.scanoutOn
	s.hw.mu.Unlock()
	return scanout.SessionScanoutInfo{Configured: on, Enabled: on}, nil
}
func (s fakePRScanout) Revoke(context.Context) error {
	s.hw.mu.Lock()
	s.hw.scanoutOn = false
	s.hw.mu.Unlock()
	return nil
}

type fakePRWindow struct{ hw *fakePRShellHardware }

func (w fakePRWindow) IsOpen() bool {
	w.hw.mu.Lock()
	defer w.hw.mu.Unlock()
	return w.hw.winOpen
}
func (w fakePRWindow) Open(context.Context, [4]uint32) error {
	w.hw.mu.Lock()
	w.hw.winOpen = true
	w.hw.mu.Unlock()
	return nil
}
func (w fakePRWindow) ZeroPc386GuestMemory(context.Context) error {
	w.hw.mu.Lock()
	w.hw.zeroed++
	w.hw.mu.Unlock()
	return nil
}
func (w fakePRWindow) ReleaseAfterQuiesce(context.Context) error {
	w.hw.mu.Lock()
	w.hw.winOpen = false
	w.hw.mu.Unlock()
	return nil
}

func buildPRShellDecoder(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "prshell-decoder")
	argv := []string{"-std=c11", "-Wall", "-Wextra", "-Werror", "-fsanitize=undefined", "-fno-sanitize-recover=all", "-DFES_NANO_PR_SHELL=1", "-I../../firmware"}
	for _, name := range []string{"nano_program.c", "nano_configuration.c", "nano_bridges.c", "tests/nano_program_test.c"} {
		argv = append(argv, filepath.Join("../../firmware", name))
	}
	argv = append(argv, "-o", bin)
	if out, err := exec.Command("cc", argv...).CombinedOutput(); err != nil {
		t.Fatalf("prshell decoder build: %v\n%s", err, out)
	}
	return bin
}

func TestProgramServiceHdmiPrShellLifecycleAndNetworkCoexistence(t *testing.T) {
	f, _, netState := newSharedMenuFixture(t)
	ctx := context.Background()

	prDecoder := buildPRShellDecoder(t)
	f.r.cpu.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.sharedShell = true

	shellPayload := make([]byte, f.r.f.loader.configuration.CoreSize)
	copy(shellPayload, []byte("pr-shell-static"))
	archive := buildTestFHShellArchive(t, shellPayload)

	memFS := newPrShellMemFS()
	store, err := prshell.OpenStore(memFS, prshell.StoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	info, created, err := store.Install(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil || !created {
		t.Fatalf("Install: created=%t err=%v", created, err)
	}
	if _, err := store.Select(ctx, info.PackageID); err != nil {
		t.Fatal(err)
	}

	progStatic, relStatic := f.s.PRShellStaticCallbacks()
	hw := &fakePRShellHardware{s: f.s, progStatic: progStatic, relStatic: relStatic}
	prCtrl, err := prshell.NewController(prshell.ControllerConfig{IO: fakePRCtrlIO{hw}, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	gp, err := prshell.NewBridgeGP(prshell.BridgeGPConfig{IO: fakePRBridgeIO{hw}, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := prshell.NewSession(prshell.SessionConfig{
		FPGA:      fakePRFPGA{hw},
		PRControl: prCtrl,
		Scanout:   fakePRScanout{hw},
		HPSWindow: fakePRWindow{hw},
		GP:        gp,
	})
	if err != nil {
		t.Fatal(err)
	}
	var prFrames int
	if err := f.s.SetHdmiPrShell(store, sess, func(context.Context, *stdimage.RGBA) error {
		prFrames++
		return nil
	}); err != nil {
		t.Fatal(err)
	}

	// Capabilities advertise de25-hdmi-pr-shell-v1 sorted & unique.
	target := programTarget{f.s, f.s.Status().Owner, "de25-test"}
	caps, apiErr := target.Capabilities(ctx)
	if apiErr != nil {
		t.Fatalf("Capabilities: %v", apiErr)
	}
	if !slices.Contains(caps.ProgrammingProfiles, "de25-hdmi-pr-shell-v1") {
		t.Fatalf("missing de25-hdmi-pr-shell-v1 in %v", caps.ProgrammingProfiles)
	}
	if !sort.StringsAreSorted(caps.ProgrammingProfiles) {
		t.Fatalf("ProgrammingProfiles not sorted: %v", caps.ProgrammingProfiles)
	}

	pausesBefore := netState.stops

	// 1. Start static shell -> idle.
	st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "start"})
	if apiErr != nil || !st.Active || st.ActivePersona != "idle" || !st.ScanoutActive {
		t.Fatalf("start st=%+v err=%v", st, apiErr)
	}
	if got := netState.stops - pausesBefore; got != 1 {
		t.Fatalf("start network stops=%d, want 1", got)
	}
	if f.cpu.kind != programRolePRShell {
		t.Fatalf("expected role=5 (programRolePRShell), got %d", f.cpu.kind)
	}

	// PresentMenu while active & idle routes to PR shell frame callback.
	if err := f.s.PresentMenu(ctx, menuFrame(0x33)); err != nil || prFrames != 1 {
		t.Fatalf("PresentMenu idle prFrames=%d err=%v", prFrames, err)
	}

	// Normal core Launch is rejected while PR shell owns FPGA.
	coreReq, _, _ := addROMProgram(t, f.r, 0, 8192)
	if _, err := f.s.Launch(ctx, f.s.Status().Generation, coreReq); !errors.Is(err, ErrProgramSession) {
		t.Fatalf("expected ErrProgramSession launching normal core while PR shell active, got %v", err)
	}

	// 2. Live persona swaps (zx81 -> 486sx -> stop_to_idle) do NOT pause EMAC0.
	st, apiErr = f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "atari_st", FirmwarePath: "/missing.rom"})
	if apiErr == nil || !strings.Contains(apiErr.Message, "firmware") || st.ActivePersona != "idle" || st.CoreRunning {
		t.Fatalf("missing firmware must leave idle held: st=%+v err=%v", st, apiErr)
	}
	st, apiErr = f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "zx81"})
	if apiErr != nil || st.ActivePersona != "zx81" || st.WindowOpen || !st.CoreRunning || st.HotSwapCount != 1 {
		t.Fatalf("switch zx81 st=%+v err=%v", st, apiErr)
	}
	if err := f.s.PresentMenu(ctx, menuFrame(0x44)); err != nil || prFrames != 1 {
		t.Fatalf("PresentMenu during zx81 should skip, prFrames=%d err=%v", prFrames, err)
	}
	st, apiErr = f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "486sx", RequiresHpsWindow: true})
	if apiErr != nil || st.ActivePersona != "486sx" || !st.WindowOpen || hw.zeroed != 1 || st.HotSwapCount != 2 {
		t.Fatalf("switch 486sx st=%+v zeroed=%d err=%v", st, hw.zeroed, apiErr)
	}
	before := hw.swaps
	for _, path := range []string{"", "/bad.rom"} {
		memFS.files["bad.rom"] = []byte{1}
		st, apiErr = f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "atari_st", FirmwarePath: path})
		if apiErr == nil || apiErr.Code != protocol.CodeBadRequest || st.Poisoned || st.ActivePersona != "486sx" || hw.swaps != before {
			t.Fatalf("prevalidation st=%+v err=%v", st, apiErr)
		}
	}
	st, apiErr = f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "zx81", FirmwarePath: "/bad.rom"})
	if apiErr == nil || apiErr.Code != protocol.CodeBadRequest || st.Poisoned || st.ActivePersona != "486sx" || hw.swaps != before {
		t.Fatalf("non-ROM st=%+v err=%v", st, apiErr)
	}
	memFS.files["atari.rom"] = make([]byte, 196608)
	st, apiErr = f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "atari_st", FirmwarePath: "/atari.rom"})
	if apiErr != nil || st.ActivePersona != "atari_st" || !st.WindowOpen || !st.CoreRunning || st.HotSwapCount != 3 {
		t.Fatalf("switch atari_st (auto HPS window) st=%+v err=%v", st, apiErr)
	}
	st, apiErr = f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "stop_to_idle"})
	if apiErr != nil || st.ActivePersona != "idle" || st.WindowOpen || st.HotSwapCount != 4 {
		t.Fatalf("stop_to_idle st=%+v err=%v", st, apiErr)
	}
	if got := netState.stops - pausesBefore; got != 1 {
		t.Fatalf("live swaps must not pause Ethernet (stops=%d, want 1)", got)
	}

	// 3. Shutdown returns cleanly to standalone MENU.
	st, apiErr = f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "shutdown"})
	if apiErr != nil || st.Active || st.ScanoutActive {
		t.Fatalf("shutdown st=%+v err=%v", st, apiErr)
	}
	if got := netState.stops - pausesBefore; got != 2 {
		t.Fatalf("shutdown network stops=%d, want 2", got)
	}
	if f.s.Status().State != ProgramReady || f.cpu.kind != programRoleMenu || f.menu.cpu.displayed != 1 {
		t.Fatalf("expected restored Ready MENU, got state=%s role=%d displayed=%d", f.s.Status().State, f.cpu.kind, f.menu.cpu.displayed)
	}
}

func TestPRShellMenuFrameIntervalBackoff(t *testing.T) {
	f, _, _ := newSharedMenuFixture(t)
	ctx := context.Background()

	prDecoder := buildPRShellDecoder(t)
	f.r.cpu.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.sharedShell = true

	shellPayload := make([]byte, f.r.f.loader.configuration.CoreSize)
	copy(shellPayload, []byte("pr-shell-backoff"))
	archive := buildTestFHShellArchive(t, shellPayload)

	memFS := newPrShellMemFS()
	store, err := prshell.OpenStore(memFS, prshell.StoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	info, created, err := store.Install(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil || !created {
		t.Fatalf("Install: created=%t err=%v", created, err)
	}
	if _, err := store.Select(ctx, info.PackageID); err != nil {
		t.Fatal(err)
	}

	progStatic, relStatic := f.s.PRShellStaticCallbacks()
	hw := &fakePRShellHardware{s: f.s, progStatic: progStatic, relStatic: relStatic}
	prCtrl, err := prshell.NewController(prshell.ControllerConfig{IO: fakePRCtrlIO{hw}, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	gp, err := prshell.NewBridgeGP(prshell.BridgeGPConfig{IO: fakePRBridgeIO{hw}, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := prshell.NewSession(prshell.SessionConfig{
		FPGA:      fakePRFPGA{hw},
		PRControl: prCtrl,
		Scanout:   fakePRScanout{hw},
		HPSWindow: fakePRWindow{hw},
		GP:        gp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetHdmiPrShell(store, sess, func(context.Context, *stdimage.RGBA) error { return nil }); err != nil {
		t.Fatal(err)
	}

	sp, err := NewProgramSerialPlatform(f.s, func() (byte, bool) { return 0, false }, func(context.Context, []byte) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	sp.SetMenuFrameInterval(time.Nanosecond)

	// Reset pacing baseline before timing backoff calls.
	if _, err := sp.Next(ctx); err != nil {
		t.Fatal(err)
	}

	// While prShellBusy is true, shouldPaceFastMenu is false and Next() waits ~50ms.
	f.s.state.prShellBusy.Store(true)
	if f.s.shouldPaceFastMenu() {
		t.Fatal("expected shouldPaceFastMenu=false while prShellBusy is true")
	}
	start := time.Now()
	if _, err := sp.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("expected >=40ms 50ms backoff while prShellBusy=true, took %v", elapsed)
	}
	f.s.state.prShellBusy.Store(false)

	// Start PR shell -> idle persona: shouldPaceFastMenu is true.
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "start"}); apiErr != nil || st.ActivePersona != "idle" {
		t.Fatalf("start st=%+v err=%v", st, apiErr)
	}
	if !f.s.shouldPaceFastMenu() {
		t.Fatal("expected shouldPaceFastMenu=true while PR shell is in idle persona")
	}

	// Switch to non-idle persona zx81: shouldPaceFastMenu is false and Next() waits ~50ms.
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "zx81"}); apiErr != nil || st.ActivePersona != "zx81" {
		t.Fatalf("switch zx81 st=%+v err=%v", st, apiErr)
	}
	if _, err := sp.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if f.s.shouldPaceFastMenu() {
		t.Fatal("expected shouldPaceFastMenu=false while PR shell is in non-idle persona zx81")
	}
	start = time.Now()
	if _, err := sp.Next(ctx); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < 40*time.Millisecond {
		t.Fatalf("expected >=40ms 50ms backoff during non-idle persona zx81, took %v", elapsed)
	}

	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "shutdown"}); apiErr != nil || st.Active {
		t.Fatalf("shutdown st=%+v err=%v", st, apiErr)
	}
}
func TestProgramServicePRShellStatusStopAndMultiInput(t *testing.T) {
	f, _, _ := newSharedMenuFixture(t)
	ctx := context.Background()

	prDecoder := buildPRShellDecoder(t)
	f.r.cpu.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.sharedShell = true

	shellPayload := make([]byte, f.r.f.loader.configuration.CoreSize)
	copy(shellPayload, []byte("pr-shell-static"))
	archive := buildTestFHShellArchive(t, shellPayload)

	memfs := newPrShellMemFS()
	store, err := prshell.OpenStore(memfs, prshell.StoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	info, _, err := store.Install(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Select(ctx, info.PackageID); err != nil {
		t.Fatal(err)
	}

	progStatic, relStatic := f.s.PRShellStaticCallbacks()
	hw := &fakePRShellHardware{
		s:           f.s,
		progStatic:  progStatic,
		relStatic:   relStatic,
		personaCaps: cg.FesComputerCapabilityVideoFixed720p60 | cg.FesComputerCapabilityKeyboardHid | cg.FesComputerCapabilityGamepadPorts | cg.FesComputerCapabilityMouseRelative,
	}
	prCtrl, err := prshell.NewController(prshell.ControllerConfig{IO: fakePRCtrlIO{hw}, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	gp, err := prshell.NewBridgeGP(prshell.BridgeGPConfig{IO: fakePRBridgeIO{hw}, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := prshell.NewSession(prshell.SessionConfig{
		FPGA:      fakePRFPGA{hw},
		PRControl: prCtrl,
		Scanout:   fakePRScanout{hw},
		HPSWindow: fakePRWindow{hw},
		GP:        gp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetHdmiPrShell(store, sess, func(context.Context, *stdimage.RGBA) error { return nil }); err != nil {
		t.Fatal(err)
	}

	backend, err := NewProgramBackend(f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := f.s.Status().Owner
	target := controllableProgramTarget{
		programTarget: programTarget{service: f.s, owner: owner, bootID: "test-boot-id"},
		backend:       backend,
	}
	src := newFakeMultiSource()
	base := &programInputBase{}
	multi, err := NewProgramMultiInputPlatform(base, backend, src, multiTestConfig())
	if err != nil {
		t.Fatal(err)
	}

	// Start PR shell -> idle persona: status is idle.
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "start"}); apiErr != nil || st.ActivePersona != "idle" {
		t.Fatalf("start st=%+v err=%v", st, apiErr)
	}
	if got := target.Status(); got.State != protocol.StateIdle {
		t.Fatalf("idle PR shell status=%+v, want idle", got)
	}

	// Switch to zx81: Protocol-2 status and backend session become active.
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "zx81"}); apiErr != nil || !st.CoreRunning {
		t.Fatalf("switch zx81 st=%+v err=%v", st, apiErr)
	}
	stActive := target.Status()
	if stActive.State != protocol.StateActive || stActive.ObservedCore == nil || *stActive.ObservedCore != "fes.zx81" || stActive.CorePackage == nil || !stActive.CorePackage.Gamepad {
		t.Fatalf("active PR shell status=%+v", stActive)
	}
	if cached := backend.cached(); cached["state"] != "active" {
		t.Fatalf("backend.cached()=%+v, want active", cached)
	}

	// Cross the PR-shell boundary while neutral so inputs arm and core is neutralized.
	if _, err := multi.Next(ctx); err != nil {
		t.Fatalf("multi.Next boundary arm: %v", err)
	}
	// Deliver keyboard, controller, and mouse updates to active PR-shell persona.
	hw.mu.Lock()
	hw.gpExchanges = nil
	hw.mu.Unlock()
	src.keys([8]byte{0, 0, 0x13}) // 'p'
	src.pads(usbhub.GamepadUpdate{
		State: usb.GamepadState{Hat: -1},
		Ports: [usbhub.MaxPlayerPorts]uint8{0x01},
	})
	src.mice(usbhub.MouseUpdate{DX: 2, DY: -3, Buttons: 1})
	if _, err := multi.Next(ctx); err != nil {
		t.Fatalf("multi.Next active PR shell: %v", err)
	}
	hw.mu.Lock()
	seenKB, seenPad, seenMouse := false, false, false
	for _, ex := range hw.gpExchanges {
		if ex[0] == cg.FesComputerOpcodeKeyboardHid && ex[1] == 1 && ex[2] == 0x0008 {
			seenKB = true
		}
		if ex[0] == cg.FesComputerOpcodeControllerButtons && ex[1] == 0 && ex[2] == 0x0001 {
			seenPad = true
		}
		if ex[0] == cg.FesComputerOpcodeMouseRelative && ex[1] == 1 {
			seenMouse = true
		}
	}
	hw.mu.Unlock()
	if !seenKB || !seenPad || !seenMouse {
		t.Fatalf("missing PR shell GP input: kb=%t pad=%t mouse=%t exchanges=%v", seenKB, seenPad, seenMouse, hw.gpExchanges)
	}

	// Ctrl+Alt+Esc neutralizes core input and emits return command ("s").
	src.keys([8]byte{0x05, 0, 0x29}) // LShift=0x02? No: LCtrl=0x01 | LAlt=0x04 = 0x05, Esc=0x29
	frame, err := multi.Next(ctx)
	if err != nil {
		t.Fatalf("multi.Next Ctrl+Alt+Esc: %v", err)
	}
	if !slices.Contains(frame.Commands, tenfoot.CommandFromKey("s")) {
		t.Fatalf("expected return command from Ctrl+Alt+Esc, got %+v", frame.Commands)
	}

	// POST /v1/stop routes through the same bound stop as Tenfoot.
	if st, apiErr := target.Stop(ctx); apiErr != nil || st.State != protocol.StateIdle {
		t.Fatalf("target.Stop st=%+v err=%v", st, apiErr)
	}
	if cached := backend.cached(); cached["state"] != "idle" {
		t.Fatalf("backend.cached() after stop=%+v, want idle", cached)
	}
	if prSt, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "status"}); apiErr != nil || !prSt.Active || prSt.CoreRunning || prSt.ActivePersona != "idle" {
		t.Fatalf("pr shell status after stop=%+v err=%v", prSt, apiErr)
	}

	// Release key before menu test and verify menu keyboard delivery resumes.
	src.keys([8]byte{0, 0, 0})
	_, _ = multi.Next(ctx)
	src.keys([8]byte{0, 0, 0x52}) // Up arrow
	frameMenu, err := multi.Next(ctx)
	if err != nil {
		t.Fatalf("multi.Next menu after stop: %v", err)
	}
	if !slices.Contains(frameMenu.Commands, tenfoot.CommandFromKey("up")) {
		t.Fatalf("expected menu 'up' command after stop_to_idle, got %+v", frameMenu.Commands)
	}

	// Ensure /api/v1/session GET also works cleanly.
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "http://native.invalid/api/v1/session", nil)
	if resp, err := backend.RoundTrip(req); err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /api/v1/session resp=%v err=%v", resp, err)
	}
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "shutdown"}); apiErr != nil || st.Active {
		t.Fatalf("shutdown st=%+v err=%v", st, apiErr)
	}
}
func TestProgramServicePRShellContentionAndRejectedSwitch(t *testing.T) {
	f, _, _ := newSharedMenuFixture(t)
	ctx := context.Background()

	prDecoder := buildPRShellDecoder(t)
	f.r.cpu.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.sharedShell = true

	shellPayload := make([]byte, f.r.f.loader.configuration.CoreSize)
	copy(shellPayload, []byte("pr-shell-static"))
	archive := buildTestFHShellArchive(t, shellPayload)

	memfs := newPrShellMemFS()
	store, err := prshell.OpenStore(memfs, prshell.StoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	info, _, err := store.Install(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Select(ctx, info.PackageID); err != nil {
		t.Fatal(err)
	}

	progStatic, relStatic := f.s.PRShellStaticCallbacks()
	hw := &fakePRShellHardware{
		s:           f.s,
		progStatic:  progStatic,
		relStatic:   relStatic,
		personaCaps: cg.FesComputerCapabilityVideoFixed720p60 | cg.FesComputerCapabilityKeyboardHid,
	}
	prCtrl, err := prshell.NewController(prshell.ControllerConfig{IO: fakePRCtrlIO{hw}, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	gp, err := prshell.NewBridgeGP(prshell.BridgeGPConfig{IO: fakePRBridgeIO{hw}, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := prshell.NewSession(prshell.SessionConfig{
		FPGA:      fakePRFPGA{hw},
		PRControl: prCtrl,
		Scanout:   fakePRScanout{hw},
		HPSWindow: fakePRWindow{hw},
		GP:        gp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetHdmiPrShell(store, sess, func(context.Context, *stdimage.RGBA) error { return nil }); err != nil {
		t.Fatal(err)
	}

	backend, err := NewProgramBackend(f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := f.s.Status().Owner
	target := controllableProgramTarget{
		programTarget: programTarget{service: f.s, owner: owner, bootID: "test-boot-id"},
		backend:       backend,
	}
	src := newFakeMultiSource()
	multi, err := NewProgramMultiInputPlatform(&programInputBase{}, backend, src, multiTestConfig())
	if err != nil {
		t.Fatal(err)
	}

	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "start"}); apiErr != nil || st.ActivePersona != "idle" {
		t.Fatalf("start st=%+v err=%v", st, apiErr)
	}
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "zx81"}); apiErr != nil || !st.CoreRunning {
		t.Fatalf("switch zx81 st=%+v err=%v", st, apiErr)
	}
	if _, err := multi.Next(ctx); err != nil {
		t.Fatalf("boundary Next: %v", err)
	}

	// P1a: prShellBusy=true skips polling without draining queued keystroke or latching fault.
	f.s.state.prShellBusy.Store(true)
	src.keys([8]byte{0, 0, 0x13}) // 'p'
	if _, err := multi.Next(ctx); err != nil {
		t.Fatalf("multi.Next while prShellBusy=true returned err=%v", err)
	}
	if backend.inputFault != nil || multi.fault != nil {
		t.Fatalf("prShellBusy latched fault: backend=%v multi=%v", backend.inputFault, multi.fault)
	}
	f.s.state.prShellBusy.Store(false)
	hw.mu.Lock()
	hw.gpExchanges = nil
	hw.mu.Unlock()
	if _, err := multi.Next(ctx); err != nil {
		t.Fatalf("multi.Next after prShellBusy=false: %v", err)
	}
	hw.mu.Lock()
	seenKey := false
	for _, ex := range hw.gpExchanges {
		if ex[0] == cg.FesComputerOpcodeKeyboardHid && ex[1] == 1 && ex[2] == 0x0008 {
			seenKey = true
		}
	}
	hw.mu.Unlock()
	if !seenKey {
		t.Fatalf("queued keystroke was lost during prShellBusy; exchanges=%v", hw.gpExchanges)
	}

	// P1b: holding f.s.state.operation causes transient ErrProgramBusy without latching input fault,
	// and retains the dequeued key-release report so the key is not left stuck held.
	f.s.state.operation.Lock()
	src.keys([8]byte{}) // release 'p'
	if _, err := multi.Next(ctx); err != nil {
		f.s.state.operation.Unlock()
		t.Fatalf("multi.Next while operation locked returned err=%v", err)
	}
	f.s.state.operation.Unlock()
	if backend.inputFault != nil || multi.fault != nil {
		t.Fatalf("operation lock latched fault: backend=%v multi=%v", backend.inputFault, multi.fault)
	}
	hw.mu.Lock()
	hw.gpExchanges = nil
	hw.mu.Unlock()
	if _, err := multi.Next(ctx); err != nil {
		t.Fatalf("multi.Next retry after operation unlock: %v", err)
	}
	hw.mu.Lock()
	seenRelease := false
	for _, ex := range hw.gpExchanges {
		if ex[0] == cg.FesComputerOpcodeKeyboardHid && ex[1] == 1 && ex[2] == 0 {
			seenRelease = true
		}
	}
	hw.mu.Unlock()
	if !seenRelease {
		t.Fatalf("queued key-release was lost during transient operation lock; exchanges=%v", hw.gpExchanges)
	}

	// P2: rejected switch (atari_st missing required firmware) preserves running zx81 cache & input.
	if _, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "atari_st"}); apiErr == nil {
		t.Fatal("expected rejected switch to atari_st without firmware")
	}
	if st := target.Status(); st.State != protocol.StateActive || st.ObservedCore == nil || *st.ObservedCore != "fes.zx81" {
		t.Fatalf("status after rejected switch=%+v, want active fes.zx81", st)
	}
	hw.mu.Lock()
	hw.gpExchanges = nil
	hw.mu.Unlock()
	src.keys([8]byte{0, 0, 0x1f}) // '2'
	if _, err := multi.Next(ctx); err != nil {
		t.Fatalf("multi.Next after rejected switch: %v", err)
	}
	hw.mu.Lock()
	seenAfterReject := false
	for _, ex := range hw.gpExchanges {
		if ex[0] == cg.FesComputerOpcodeKeyboardHid && ex[1] == 1 && ex[2] == 0x8000 {
			seenAfterReject = true
		}
	}
	hw.mu.Unlock()
	if !seenAfterReject {
		t.Fatalf("keyboard input broken after rejected switch; exchanges=%v", hw.gpExchanges)
	}

	// Stop still returns zx81 cleanly to idle.
	if st, apiErr := target.Stop(ctx); apiErr != nil || st.State != protocol.StateIdle {
		t.Fatalf("target.Stop after rejected switch st=%+v err=%v", st, apiErr)
	}
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "shutdown"}); apiErr != nil || st.Active {
		t.Fatalf("shutdown st=%+v err=%v", st, apiErr)
	}
}

func buildTestFHShellArchiveWithCapture(t *testing.T, shellBytes []byte, captureByPersona map[string]string) []byte {
	t.Helper()
	rawArchive := buildTestFHShellArchive(t, shellBytes)
	tr := tar.NewReader(bytes.NewReader(rawArchive))
	members := make(map[string][]byte)
	var order []string
	for {
		hdr, err := tr.Next()
		if err != nil {
			break
		}
		var b bytes.Buffer
		if _, err := b.ReadFrom(tr); err != nil {
			t.Fatal(err)
		}
		members[hdr.Name] = b.Bytes()
		order = append(order, hdr.Name)
	}
	var man map[string]any
	if err := json.Unmarshal(members["manifest.json"], &man); err != nil {
		t.Fatal(err)
	}
	for _, entry := range man["personas"].([]any) {
		m := entry.(map[string]any)
		if capVal, ok := captureByPersona[m["id"].(string)]; ok {
			m["capture"] = capVal
		}
	}
	delete(man, "package_id")
	canon, err := canonicalProgramRecord(man)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	h.Write([]byte("fes-hdmi-pr-shell-bundle-v1"))
	h.Write([]byte{0})
	h.Write(bytes.TrimSpace(canon))
	man["package_id"] = hex.EncodeToString(h.Sum(nil))
	manRaw, _ := json.Marshal(man)
	members["manifest.json"] = manRaw

	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	for _, name := range order {
		data := members[name]
		hdr := &tar.Header{Name: name, Mode: 0o444, Size: int64(len(data))}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return out.Bytes()
}

func TestProgramServiceHdmiPrShellCpuHdmiAndSessionDisplay(t *testing.T) {
	f, _, _ := newSharedMenuFixture(t)
	ctx := context.Background()

	prDecoder := buildPRShellDecoder(t)
	f.r.cpu.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.sharedShell = true

	shellPayload := make([]byte, f.r.f.loader.configuration.CoreSize)
	copy(shellPayload, []byte("pr-shell-capture"))
	archive := buildTestFHShellArchiveWithCapture(t, shellPayload, map[string]string{
		"zx81": "de25-native",
	})

	memFS := newPrShellMemFS()
	store, err := prshell.OpenStore(memFS, prshell.StoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	info, created, err := store.Install(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil || !created {
		t.Fatalf("Install: created=%t err=%v", created, err)
	}
	if _, err := store.Select(ctx, info.PackageID); err != nil {
		t.Fatal(err)
	}

	progStatic, relStatic := f.s.PRShellStaticCallbacks()
	hw := &fakePRShellHardware{s: f.s, progStatic: progStatic, relStatic: relStatic}
	prCtrl, err := prshell.NewController(prshell.ControllerConfig{IO: fakePRCtrlIO{hw}, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	gp, err := prshell.NewBridgeGP(prshell.BridgeGPConfig{IO: fakePRBridgeIO{hw}, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := prshell.NewSession(prshell.SessionConfig{
		FPGA:      fakePRFPGA{hw},
		PRControl: prCtrl,
		Scanout:   fakePRScanout{hw},
		HPSWindow: fakePRWindow{hw},
		GP:        gp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetHdmiPrShell(store, sess, func(context.Context, *stdimage.RGBA) error { return nil }); err != nil {
		t.Fatal(err)
	}
	backend, err := NewProgramBackend(f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	client := hostclient.NewClient("http://native.invalid", &http.Client{Transport: backend})
	source := newFakeMultiSource()
	multi, err := NewProgramMultiInputPlatform(&programInputBase{}, backend, source, multiTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	frame := stdimage.NewRGBA(stdimage.Rect(0, 0, cpuhdmi.OutWidth, cpuhdmi.OutHeight))
	frame.Pix[0], frame.Pix[3] = 255, 255
	menuPlatform, err := NewProgramMenuPlatform(f.s, &programInputBase{}, func() *stdimage.RGBA { return frame })
	if err != nil {
		t.Fatalf("NewProgramMenuPlatform: %v", err)
	}

	cpuBackend := newTestCpuHdmiBackend(t)
	openCalls := 0
	f.s.state.prShellCpuHdmiBackendOpen = func(context.Context, *programService) (cpuhdmi.Backend, error) {
		openCalls++
		return cpuBackend, nil
	}

	if _, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "start", PackageID: info.PackageID}); apiErr != nil {
		t.Fatalf("start: %v", apiErr)
	}

	// Switch to capture-capable zx81: requires HPS window auto-open (not requested explicitly).
	hw.mu.Lock()
	hw.personaCaps = cg.FesComputerCapabilityMemoryHpsDdr | cg.FesComputerCapabilityKeyboardHid
	hw.mu.Unlock()
	if _, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "zx81"}); apiErr != nil {
		t.Fatalf("switch zx81: %v", apiErr)
	}
	if openCalls != 1 {
		t.Fatalf("expected CPU-HDMI backend opened once on switch, got %d", openCalls)
	}

	target := programTarget{f.s, f.s.Status().Owner, "de25-test"}
	st := target.Status()
	if st.State != protocol.StateActive || st.CorePackage == nil {
		t.Fatalf("expected active core package status, got %+v", st)
	}
	if !protocol.CpuHdmiCapable(st.CorePackage) || !protocol.SessionDisplayCapable(st.CorePackage) {
		t.Fatalf("expected CpuHdmiCapable and SessionDisplayCapable true, got %+v", st.CorePackage)
	}

	binding := protocol.DevelopmentMediaBinding{
		PackageID:  st.CorePackage.PackageID,
		Generation: st.CorePackage.Generation,
	}
	cSt, apiErr := f.s.CpuHdmi(ctx, protocol.CpuHdmiRequest{Action: "status"}, binding)
	if apiErr != nil || cSt.State != "running" {
		t.Fatalf("CpuHdmi(status) = (%+v, %v), want running", cSt, apiErr)
	}

	// Wrong generation must be rejected.
	wrongBinding := binding
	wrongBinding.Generation++
	if _, apiErr := f.s.CpuHdmi(ctx, protocol.CpuHdmiRequest{Action: "status"}, wrongBinding); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("expected CodeBusy for wrong generation, got %v", apiErr)
	}

	// Session display focus + ProgramMenuPlatform.Present routes Tenfoot frames into CPU-HDMI overlay.
	play, err := client.Session(ctx)
	if err != nil || play.ID == "" || play.Target != "de25-nano" || play.TargetID == "" {
		t.Fatalf("Tenfoot PR session: %+v, %v", play, err)
	}
	foreign := play
	foreign.ID += "-stale"
	if _, err := client.SetSessionDisplayForSession(ctx, foreign, protocol.SessionDisplayFocused); err == nil {
		t.Fatal("foreign session opened the overlay")
	}
	if _, err := client.SetSessionDisplayForSession(ctx, play, protocol.SessionDisplayFocused); err != nil {
		t.Fatalf("SetSessionDisplayForSession(focused): %v", err)
	}
	multiNext(t, multi, "focus PR overlay")
	source.pads(usbhub.GamepadUpdate{State: usb.GamepadState{Hat: -1}, HomePressed: true})
	multiNext(t, multi, "Home in PR overlay", tenfoot.CmdHome)
	hw.mu.Lock()
	hw.gpExchanges = nil
	hw.mu.Unlock()
	if err := multi.TapGuestKey(ctx, binding.PackageID, binding.Generation, 0x1f, 2); err != nil {
		t.Fatal(err)
	}
	hw.mu.Lock()
	var keys [][3]uint32
	for _, ex := range hw.gpExchanges {
		if ex[0] == cg.FesComputerOpcodeKeyboardHid {
			keys = append(keys, ex)
		}
	}
	hw.mu.Unlock()
	const key = cg.FesComputerOpcodeKeyboardHid
	if !slices.Equal(keys, [][3]uint32{{key, 8, 2}, {key, 1, 1 << 15}, {key, 1, 0}, {key, 8, 0}}) {
		t.Fatalf("PR keyboard chord and release: %x", keys)
	}
	if !f.s.SessionDisplayFocused() {
		t.Fatal("expected SessionDisplayFocused true")
	}
	if err := menuPlatform.Present(ctx, tenfoot.Snapshot{}); err != nil {
		t.Fatalf("menuPlatform.Present: %v", err)
	}
	f.s.state.cpuHdmi.mu.Lock()
	hasOverlay := f.s.state.cpuHdmi.hasOverlay
	f.s.state.cpuHdmi.mu.Unlock()
	if !hasOverlay {
		t.Fatal("expected ProgramMenuPlatform.Present to push Tenfoot frame to CPU-HDMI overlay")
	}
	if apiErr := f.s.SetSessionDisplay(ctx, protocol.SessionDisplayClosed, binding); apiErr != nil {
		t.Fatalf("SetSessionDisplay(closed): %v", apiErr)
	}
	if f.s.SessionDisplayFocused() {
		t.Fatal("expected SessionDisplayFocused false")
	}

	// Custom CpuHdmi stop + start with scale/crt works.
	if cSt, apiErr := f.s.CpuHdmi(ctx, protocol.CpuHdmiRequest{Action: "stop"}, binding); apiErr != nil || cSt.State != "stopped" {
		t.Fatalf("CpuHdmi(stop) = (%+v, %v)", cSt, apiErr)
	}
	// While stopped, SetSessionDisplay(visible) is rejected cleanly.
	if apiErr := f.s.SetSessionDisplay(ctx, protocol.SessionDisplayFocused, binding); apiErr == nil || apiErr.Code != protocol.CodeUnavailable {
		t.Fatalf("expected CodeUnavailable when CPU-HDMI stopped, got %v", apiErr)
	}
	if cSt, apiErr := f.s.CpuHdmi(ctx, protocol.CpuHdmiRequest{Action: "start", Mode: "frame", Scale: "nearest", CRT: "scanlines"}, binding); apiErr != nil || cSt.State != "running" || cSt.Scale != "nearest" || cSt.CRT != "scanlines" {
		t.Fatalf("CpuHdmi(start custom) = (%+v, %v)", cSt, apiErr)
	}

	// Rejected precheck switch (atari_st missing firmware) restores CPU-HDMI
	// with custom config and leaves the keyboard in control of input.
	if _, err := client.SetSessionDisplayForSession(ctx, play, protocol.SessionDisplayFocused); err != nil {
		t.Fatal(err)
	}
	if _, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "atari_st"}); apiErr == nil {
		t.Fatal("expected rejected switch to atari_st without firmware")
	}
	if !f.s.SessionDisplayFocused() {
		t.Fatal("rejected switch returned input to the guest")
	}
	if cSt, apiErr := f.s.CpuHdmi(ctx, protocol.CpuHdmiRequest{Action: "status"}, binding); apiErr != nil || cSt.State != "running" || cSt.Scale != "nearest" || cSt.CRT != "scanlines" {
		t.Fatalf("expected CPU-HDMI restored with custom config after rejected switch, got (%+v, %v)", cSt, apiErr)
	}

	// If the same persona survives but its worker cannot restart, keep
	// physical input fenced and decline taps from the invisible keyboard.
	open := f.s.state.prShellCpuHdmiBackendOpen
	f.s.state.prShellCpuHdmiBackendOpen = func(context.Context, *programService) (cpuhdmi.Backend, error) {
		return nil, errors.New("display unavailable")
	}
	if _, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "atari_st"}); apiErr == nil {
		t.Fatal("expected second switch rejection")
	}
	if !f.s.SessionDisplayFocused() || !errors.Is(multi.TapGuestKey(ctx, binding.PackageID, binding.Generation, 0x28, 0), ErrProgramSession) {
		t.Fatal("input escaped the fence after a failed worker restart")
	}
	f.s.state.prShellCpuHdmiBackendOpen = open
	if _, apiErr := f.s.CpuHdmi(ctx, protocol.CpuHdmiRequest{Action: "start"}, binding); apiErr != nil {
		t.Fatalf("worker recovery: %v", apiErr)
	}

	// If stopCpuHdmi fails (e.g. canceled context before worker confirms exit),
	// switch/stop_to_idle/shutdown must fail closed and retain worker ownership.
	cancelCtx, cancel := context.WithCancel(ctx)
	cancel()
	f.s.state.cpuHdmi.mu.Lock()
	origWorker := f.s.state.cpuHdmi.worker
	f.s.state.cpuHdmi.mu.Unlock()
	if stopErr := f.s.state.stopCpuHdmi(cancelCtx); stopErr == nil {
		// In case the loop exited before observing cancelCtx, skip the negative check.
		t.Log("worker stopped before observing pre-canceled context")
	} else {
		f.s.state.cpuHdmi.mu.Lock()
		kept := f.s.state.cpuHdmi.worker
		f.s.state.cpuHdmi.mu.Unlock()
		if kept != origWorker || kept == nil {
			t.Fatalf("stopCpuHdmi cleared worker on error: got %v, want %v", kept, origWorker)
		}
	}
	if _, apiErr := f.s.HdmiPrShell(cancelCtx, protocol.HdmiPrShellRequest{Action: "stop_to_idle"}); apiErr == nil {
		t.Fatal("expected stop_to_idle error with canceled context")
	}

	// StopToIdle stops CPU-HDMI without revoking persistent shell scanout.
	if _, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "stop_to_idle"}); apiErr != nil {
		t.Fatalf("stop_to_idle: %v", apiErr)
	}
	hw.mu.Lock()
	scanoutStillOn := hw.scanoutOn
	hw.mu.Unlock()
	if !scanoutStillOn {
		t.Fatal("StopToIdle unexpectedly stopped persistent scanout")
	}
	if f.s.state.cpuHdmi.worker != nil {
		t.Fatal("expected CPU-HDMI worker nil after StopToIdle")
	}

	// Legacy (non-capture) persona: switch to 486sx (no "capture" field in manifest).
	hw.mu.Lock()
	hw.personaCaps = cg.FesComputerCapabilityMemoryHpsDdr | cg.FesComputerCapabilityPc386Machine | cg.FesComputerCapabilityVideoFixed720p60
	hw.mu.Unlock()
	openBefore := openCalls
	if _, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "486sx"}); apiErr != nil {
		t.Fatalf("switch legacy 486sx: %v", apiErr)
	}
	if openCalls != openBefore {
		t.Fatalf("legacy persona unexpectedly opened CPU-HDMI backend")
	}
	legacySt := target.Status()
	if legacySt.CorePackage == nil || protocol.CpuHdmiCapable(legacySt.CorePackage) || protocol.SessionDisplayCapable(legacySt.CorePackage) {
		t.Fatalf("expected legacy persona not CPU-HDMI/session-display capable, got %+v", legacySt.CorePackage)
	}
	legacyBind := protocol.DevelopmentMediaBinding{
		PackageID:  legacySt.CorePackage.PackageID,
		Generation: legacySt.CorePackage.Generation,
	}
	if _, apiErr := f.s.CpuHdmi(ctx, protocol.CpuHdmiRequest{Action: "status"}, legacyBind); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("expected CodeBusy for CpuHdmi on legacy persona, got %v", apiErr)
	}
	if apiErr := f.s.SetSessionDisplay(ctx, protocol.SessionDisplayFocused, legacyBind); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("expected CodeBusy for SetSessionDisplay on legacy persona, got %v", apiErr)
	}

	replacement, err := client.Session(ctx)
	if err != nil || replacement.ID == play.ID || replacement.CorePackage == nil || replacement.CorePackage.Generation != legacyBind.Generation {
		t.Fatalf("cached session does not follow the PR switch: %+v %v", replacement, err)
	}
	if result, err := client.StopExpectedStamped(ctx, play, hostclient.ClientStamp{}); err != nil || result.ErrorCode != "SESSION_CHANGED" {
		t.Fatalf("old play failed to reject the replacement persona: %+v %v", result, err)
	}
	if result, err := client.StopExpectedStamped(ctx, replacement, hostclient.ClientStamp{}); err != nil || result.State != "idle" || result.ErrorCode != "" {
		t.Fatalf("bound PR Stop failed: %+v %v", result, err)
	}
	if _, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "shutdown"}); apiErr != nil {
		t.Fatalf("shutdown: %v", apiErr)
	}
}

type fakePRCpuHdmiScanoutProvider struct {
	arena     []byte
	orders    int
	backSlot  uint8
	published []uint8
	polled    int
	revoked   int
}

func (s *fakePRCpuHdmiScanoutProvider) Start(context.Context, [4]uint32) error { return nil }
func (s *fakePRCpuHdmiScanoutProvider) PollScanout(context.Context) (scanout.SessionScanoutInfo, error) {
	s.polled++
	return scanout.SessionScanoutInfo{DisplayedSequence: 42, Underflows: 1}, nil
}
func (s *fakePRCpuHdmiScanoutProvider) PublishSlot(_ context.Context, slot uint8) (scanout.SessionScanoutInfo, error) {
	s.published = append(s.published, slot)
	return scanout.SessionScanoutInfo{DisplayedSequence: 43, SubmitUS: 100}, nil
}
func (s *fakePRCpuHdmiScanoutProvider) Revoke(context.Context) error {
	s.revoked++
	return nil
}
func (s *fakePRCpuHdmiScanoutProvider) CpuHdmiScanoutArena() ([]byte, func(), bool) {
	return s.arena, func() { s.orders++ }, true
}
func (s *fakePRCpuHdmiScanoutProvider) BackSlot() (uint8, error) {
	return s.backSlot, nil
}

type fakePRCpuHdmiCaptureProvider struct {
	slice []byte
}

func (w *fakePRCpuHdmiCaptureProvider) IsOpen() bool                               { return true }
func (w *fakePRCpuHdmiCaptureProvider) Open(context.Context, [4]uint32) error      { return nil }
func (w *fakePRCpuHdmiCaptureProvider) ZeroPc386GuestMemory(context.Context) error { return nil }
func (w *fakePRCpuHdmiCaptureProvider) ReleaseAfterQuiesce(context.Context) error {
	return nil
}
func (w *fakePRCpuHdmiCaptureProvider) CpuHdmiCaptureSlice(_, length uint64) ([]byte, error) {
	if uint64(len(w.slice)) < length {
		return nil, errors.New("capture slice too small")
	}
	return w.slice[:length], nil
}

func TestPRShellCpuHdmiBackendNonDestructiveClose(t *testing.T) {
	scan := &fakePRCpuHdmiScanoutProvider{
		arena:    make([]byte, cg.FesDe25ScanoutAllocationBytes),
		backSlot: 1,
	}
	capBuf := make([]byte, cpuhdmi.CaptureSlotCount*cpuhdmi.CaptureSlotBytes)
	// Write a known trailer word and palette entry in slot 0.
	trailerOff := cpuhdmi.CaptureTrailerOffset + 4
	binary.LittleEndian.PutUint32(capBuf[trailerOff:trailerOff+4], 0xdeadbeef)
	palOff := cpuhdmi.CapturePaletteByteOffset + 3*4
	binary.LittleEndian.PutUint32(capBuf[palOff:palOff+4], 0x00112233)
	win := &fakePRCpuHdmiCaptureProvider{slice: capBuf}

	b := &prShellCpuHdmiBackend{
		scanout:      scan,
		scanProvider: scan,
		capProvider:  win,
	}
	m, err := b.Open()
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if m.CaptureSlots[0] == 0 || m.ScanoutSlots[0] == 0 {
		t.Fatalf("expected non-zero mapping pointers: %+v", m)
	}
	if got := b.ReadTrailerWord(0, 1); got != 0xdeadbeef {
		t.Fatalf("ReadTrailerWord = %#x, want 0xdeadbeef", got)
	}
	var pal [256]uint32
	b.ReadPalette(0, &pal)
	if pal[3] != 0x00112233 {
		t.Fatalf("ReadPalette[3] = %#x, want 0x00112233", pal[3])
	}
	slot, err := b.BackSlot()
	if err != nil || slot != 1 {
		t.Fatalf("BackSlot = (%d, %v), want (1, nil)", slot, err)
	}
	pub, err := b.PublishScanoutSlot(1)
	if err != nil || pub.DisplayedSequence != 43 || len(scan.published) != 1 || scan.published[0] != 1 {
		t.Fatalf("PublishScanoutSlot = (%+v, %v), published=%v", pub, err, scan.published)
	}
	poll, err := b.PollScanout()
	if err != nil || poll.DisplayedSequence != 42 || poll.Underflows != 1 {
		t.Fatalf("PollScanout = (%+v, %v)", poll, err)
	}
	if err := b.SetScanoutCrop(true); !errors.Is(err, cpuhdmi.ErrCropUnsupported) {
		t.Fatalf("SetScanoutCrop = %v, want ErrCropUnsupported", err)
	}
	if err := b.SetPresenterSuppressed(true); err != nil {
		t.Fatalf("SetPresenterSuppressed = %v, want nil", err)
	}
	b.CleanScanoutRange(0, 64)
	b.WriteFence()
	if scan.orders < 2 {
		t.Fatalf("expected order barriers called, got %d", scan.orders)
	}
	b.Close()
	if scan.revoked != 0 {
		t.Fatalf("prShellCpuHdmiBackend.Close() must NOT revoke persistent scanout, revoked=%d", scan.revoked)
	}
}

func TestRemoteInputBridgePRShellPersonas(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()

	f, _, _ := newSharedMenuFixture(t)
	prDecoder := buildPRShellDecoder(t)
	f.r.cpu.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.decoder = prDecoder
	f.cpu.selectedMenuCPU.configuration.sharedShell = true

	shellPayload := make([]byte, f.r.f.loader.configuration.CoreSize)
	copy(shellPayload, []byte("pr-shell-remote-input"))
	archive := buildTestFHShellArchive(t, shellPayload)

	memfs := newPrShellMemFS()
	store, err := prshell.OpenStore(memfs, prshell.StoreConfig{})
	if err != nil {
		t.Fatal(err)
	}
	info, _, err := store.Install(ctx, int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.Select(ctx, info.PackageID); err != nil {
		t.Fatal(err)
	}

	progStatic, relStatic := f.s.PRShellStaticCallbacks()
	hw := &fakePRShellHardware{
		s:           f.s,
		progStatic:  progStatic,
		relStatic:   relStatic,
		personaCaps: cg.FesComputerCapabilityVideoFixed720p60,
	}
	prCtrl, err := prshell.NewController(prshell.ControllerConfig{IO: fakePRCtrlIO{hw}, AllowCorePersonas: true, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	gp, err := prshell.NewBridgeGP(prshell.BridgeGPConfig{IO: fakePRBridgeIO{hw}, Yield: func() {}})
	if err != nil {
		t.Fatal(err)
	}
	sess, err := prshell.NewSession(prshell.SessionConfig{
		FPGA:      fakePRFPGA{hw},
		PRControl: prCtrl,
		Scanout:   fakePRScanout{hw},
		HPSWindow: fakePRWindow{hw},
		GP:        gp,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.SetHdmiPrShell(store, sess, func(context.Context, *stdimage.RGBA) error { return nil }); err != nil {
		t.Fatal(err)
	}

	backend, err := NewProgramBackend(f.s, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := f.s.Status().Owner
	target := controllableProgramTarget{
		programTarget: programTarget{service: f.s, owner: owner, bootID: "test-boot-id"},
		backend:       backend,
	}
	src := newFakeMultiSource()
	src.enumerated = true
	virt := NewVirtualMultiSource(src)
	defer virt.Close()
	multi, err := NewProgramMultiInputPlatform(&programInputBase{}, backend, virt, multiTestConfig())
	if err != nil {
		t.Fatal(err)
	}
	const bootID = "boot-pr-shell-remote-input"
	bridge := NewRemoteInputBridge(virt, f.s, bootID)
	bridge.heartbeatTimeout = 250 * time.Millisecond

	tok := bytes.Repeat([]byte{0x5a}, 32)
	tokHex := hex.EncodeToString(tok)

	// Start -> idle: Attach returns nil LocalKeyboardBinding.
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "start"}); apiErr != nil || st.ActivePersona != "idle" {
		t.Fatalf("start st=%+v err=%v", st, apiErr)
	}
	binding, err := bridge.Attach(ctx, agentapi.RemoteInputSpec{Session: 10, Token: tok, Core: "fes.zx81"})
	if err != nil || binding != nil {
		t.Fatalf("Attach idle = (%+v, %v), want nil binding", binding, err)
	}

	// Switch to zx81 without KeyboardHid cap: Attach returns nil & GrantLocalKeyboard fails.
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "zx81"}); apiErr != nil || !st.CoreRunning {
		t.Fatalf("switch zx81 (no HID) st=%+v err=%v", st, apiErr)
	}
	if binding, err = bridge.Attach(ctx, agentapi.RemoteInputSpec{Session: 11, Token: tok, Core: "fes.zx81"}); err != nil || binding != nil {
		t.Fatalf("Attach non-HID PR persona = (%+v, %v), want nil binding", binding, err)
	}
	stNoHID := target.Status()
	if err := bridge.GrantLocalKeyboard(ctx, 11, agentapi.LocalKeyboardBinding{
		RuntimeInstance: InputAgentInstanceID(bootID),
		PackageID:       stNoHID.CorePackage.PackageID,
		Generation:      stNoHID.CorePackage.Generation,
	}); err == nil {
		t.Fatal("expected GrantLocalKeyboard failure without KeyboardHid cap")
	}

	// Stop to idle and switch to zx81 WITH KeyboardHid cap.
	if _, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "stop_to_idle"}); apiErr != nil {
		t.Fatalf("stop_to_idle: %v", apiErr)
	}
	hw.mu.Lock()
	hw.personaCaps = cg.FesComputerCapabilityVideoFixed720p60 | cg.FesComputerCapabilityKeyboardHid
	hw.mu.Unlock()
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "switch", Persona: "zx81"}); apiErr != nil || !st.CoreRunning {
		t.Fatalf("switch zx81 (with HID) st=%+v err=%v", st, apiErr)
	}
	stHID := target.Status()
	binding, err = bridge.Attach(ctx, agentapi.RemoteInputSpec{Session: 12, Token: tok, Core: "fes.zx81"})
	if err != nil || binding == nil || binding.PackageID != stHID.CorePackage.PackageID || binding.Generation != stHID.CorePackage.Generation {
		t.Fatalf("Attach HID PR persona = (%+v, %v), want pkg=%s gen=%d", binding, err, stHID.CorePackage.PackageID, stHID.CorePackage.Generation)
	}
	if err := bridge.GrantLocalKeyboard(ctx, 12, *binding); err != nil {
		t.Fatalf("GrantLocalKeyboard HID PR persona: %v", err)
	}
	wrongGen := *binding
	wrongGen.Generation++
	if err := bridge.GrantLocalKeyboard(ctx, 12, wrongGen); err == nil {
		t.Fatal("expected GrantLocalKeyboard failure on wrong PR-shell generation")
	}
	wrongPkg := *binding
	wrongPkg.PackageID = strings.Repeat("0", 64)
	if err := bridge.GrantLocalKeyboard(ctx, 12, wrongPkg); err == nil {
		t.Fatal("expected GrantLocalKeyboard failure on wrong PR-shell package ID")
	}

	// Arm multi input on neutral PR-shell boundary.
	if _, err := multi.Next(ctx); err != nil {
		t.Fatalf("boundary multi.Next: %v", err)
	}

	sendStreamHello := func(cli net.Conn) *bufio.Reader {
		t.Helper()
		if _, wErr := io.WriteString(cli, `{"version":1,"session":12,"core":"fes.zx81","proof":"`+tokHex+`"}`+"\n"); wErr != nil {
			t.Fatalf("write hello: %v", wErr)
		}
		r := bufio.NewReader(cli)
		if w, rErr := r.ReadString('\n'); rErr != nil || strings.TrimSpace(w) != `{"ok":true}` {
			t.Fatalf("welcome = (%q, %v)", w, rErr)
		}
		return r
	}
	sendFrame := func(cli net.Conn, fr protocol.InputFrame) {
		t.Helper()
		wire, encErr := protocol.EncodeInputFrame(fr)
		if encErr != nil {
			t.Fatalf("EncodeInputFrame: %v", encErr)
		}
		if _, wErr := cli.Write(wire); wErr != nil {
			t.Fatalf("write frame: %v", wErr)
		}
	}

	// Wrong ServerMonoNS on InputTypeTap must return InputFlagReceiptRejected.
	cliBad, srvBad := net.Pipe()
	badDone := make(chan error, 1)
	go func() {
		badDone <- bridge.ServeStream(ctx, 12, srvBad, nil)
		_ = srvBad.Close()
	}()
	rBad := sendStreamHello(cliBad)
	sendFrame(cliBad, protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypePing, Flags: protocol.InputFlagTapProbe, Session: 12},
		ClientMonoNS: 1,
	})
	rcpt, err := protocol.DecodeInputFrame(rBad, 4096)
	if err != nil || rcpt.Header.Flags != protocol.InputFlagTapSupported {
		t.Fatalf("tap probe receipt = (%+v, %v)", rcpt, err)
	}
	sendFrame(cliBad, protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypeTap, Session: 12},
		Seq:          1,
		ClientMonoNS: 2,
		ServerMonoNS: binding.Generation + 99,
		Action:       1,
		Code:         0x1013, // 'p'
		Value:        protocol.InputTapHoldMS,
	})
	rcpt, err = protocol.DecodeInputFrame(rBad, 4096)
	if err != nil || rcpt.Header.Flags&protocol.InputFlagReceiptRejected == 0 {
		t.Fatalf("wrong-gen tap receipt = (%+v, %v), want rejected", rcpt, err)
	}
	_ = cliBad.Close()
	<-badDone

	// Valid InputTypeTap with binding.Generation delivers press & release via multi.Next -> GP bridge.
	hw.mu.Lock()
	hw.gpExchanges = nil
	hw.mu.Unlock()
	cliOK, srvOK := net.Pipe()
	okDone := make(chan error, 1)
	go func() {
		okDone <- bridge.ServeStream(ctx, 12, srvOK, nil)
		_ = srvOK.Close()
	}()
	rOK := sendStreamHello(cliOK)
	sendFrame(cliOK, protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypePing, Flags: protocol.InputFlagTapProbe, Session: 12},
		ClientMonoNS: 10,
	})
	if rcpt, err = protocol.DecodeInputFrame(rOK, 4096); err != nil || rcpt.Header.Flags != protocol.InputFlagTapSupported {
		t.Fatalf("ok tap probe = (%+v, %v)", rcpt, err)
	}
	sendFrame(cliOK, protocol.InputFrame{
		Header:       protocol.InputHeader{Type: protocol.InputTypeTap, Session: 12},
		Seq:          1,
		ClientMonoNS: 11,
		ServerMonoNS: binding.Generation,
		Action:       1,
		Code:         0x1013, // 'p'
		Value:        protocol.InputTapHoldMS,
	})
	if rcpt, err = protocol.DecodeInputFrame(rOK, 4096); err != nil || rcpt.Header.Flags != 0 {
		t.Fatalf("valid PR tap receipt = (%+v, %v)", rcpt, err)
	}
	_ = cliOK.Close()
	<-okDone

	if _, err := multi.Next(ctx); err != nil {
		t.Fatalf("multi.Next after remote PR tap: %v", err)
	}
	hw.mu.Lock()
	seenPress, seenRelease := false, false
	for _, ex := range hw.gpExchanges {
		if ex[0] == cg.FesComputerOpcodeKeyboardHid && ex[1] == 1 && ex[2] == 0x0008 {
			seenPress = true
		}
		if seenPress && ex[0] == cg.FesComputerOpcodeKeyboardHid && ex[1] == 1 && ex[2] == 0 {
			seenRelease = true
		}
	}
	hw.mu.Unlock()
	if !seenPress || !seenRelease {
		t.Fatalf("remote PR tap missing GP press/release: press=%t release=%t exchanges=%v", seenPress, seenRelease, hw.gpExchanges)
	}

	// Stop to idle: Attach returns nil binding again.
	if st, apiErr := target.Stop(ctx); apiErr != nil || st.State != protocol.StateIdle {
		t.Fatalf("target.Stop st=%+v err=%v", st, apiErr)
	}
	if binding, err = bridge.Attach(ctx, agentapi.RemoteInputSpec{Session: 13, Token: tok, Core: "fes.zx81"}); err != nil || binding != nil {
		t.Fatalf("Attach after stop_to_idle = (%+v, %v), want nil binding", binding, err)
	}
	if st, apiErr := f.s.HdmiPrShell(ctx, protocol.HdmiPrShellRequest{Action: "shutdown"}); apiErr != nil || st.Active {
		t.Fatalf("shutdown st=%+v err=%v", st, apiErr)
	}
}
