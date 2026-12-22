package agent_test

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/agent"
	"github.com/fes-system/fes/sources/software/internal/hdmiprshell"
	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellFakeRuntime struct {
	fakeRuntime
	calls           []protocol.HdmiPrShellRequest
	reply           protocol.HdmiPrShellStatus
	failErr         *protocol.APIError
	syncReconcile   bool
	reconcilePkgID  string
	generation      uint64
}

func (r *hdmiPrShellFakeRuntime) HdmiPrShell(_ context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	r.calls = append(r.calls, req)
	if r.failErr != nil {
		return r.reply, r.failErr
	}
	out := r.reply
	switch req.Action {
	case "start":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = "idle"
		if r.syncReconcile {
			r.reconciled = protocol.Status{State: protocol.StateIdle}
		}
	case "switch":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = req.Persona
		out.WindowOpen = req.RequiresHpsWindow
		out.CoreRunning = true
		if r.syncReconcile {
			r.generation++
			sys := protocol.System(req.Persona)
			core := "fes." + req.Persona
			r.reconciled = protocol.Status{
				State:        protocol.StateActive,
				System:       &sys,
				ExpectedCore: &core,
				ObservedCore: &core,
				Development:  true,
				CorePackage: &protocol.CorePackageStatus{
					PackageID:  r.reconcilePkgID,
					Generation: r.generation,
				},
			}
		}
	case "stop_to_idle":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = "idle"
		if r.syncReconcile {
			r.reconciled = protocol.Status{State: protocol.StateIdle}
		}
	case "shutdown":
		out.Active = false
		out.ScanoutActive = false
		if r.syncReconcile {
			r.reconciled = protocol.Status{State: protocol.StateIdle}
		}
	}
	return out, nil
}

func TestHdmiPrShellCoordinatorLifecycleAndPoisonReconcile(t *testing.T) {
	rt := &hdmiPrShellFakeRuntime{
		fakeRuntime: fakeRuntime{
			health:     protocol.Health{Ready: true},
			reconciled: protocol.Status{State: protocol.StateIdle},
		},
		reply: protocol.HdmiPrShellStatus{Supported: true},
	}
	c := agent.New(rt, time.Second, time.Second)
	c.Initialize(context.Background())

	got, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "status"})
	if apiErr != nil || !got.Supported || got.Active {
		t.Fatalf("status = (%+v, %v)", got, apiErr)
	}
	got, apiErr = c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", BundlePath: "/tmp/pr-shell"})
	if apiErr != nil || !got.Active || got.ActivePersona != "idle" {
		t.Fatalf("start = (%+v, %v)", got, apiErr)
	}
	got, apiErr = c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "switch", Persona: "486sx", RequiresHpsWindow: true})
	if apiErr != nil || !got.WindowOpen || got.ActivePersona != "486sx" {
		t.Fatalf("switch = (%+v, %v)", got, apiErr)
	}
	if len(rt.calls) != 3 {
		t.Fatalf("calls = %d, want 3", len(rt.calls))
	}

	// Ordinary Stop / lease cleanup tears down an active shell session even while Coordinator state is idle.
	if st, apiErr := c.Stop(context.Background()); apiErr != nil || st.State != protocol.StateIdle || rt.stopCalls != 1 {
		t.Fatalf("stop active shell = (%+v, %v) stopCalls=%d", st, apiErr, rt.stopCalls)
	}
	if st, apiErr := c.Stop(context.Background()); apiErr != nil || st.State != protocol.StateIdle || rt.stopCalls != 1 {
		t.Fatalf("second idle stop = (%+v, %v) stopCalls=%d", st, apiErr, rt.stopCalls)
	}

	// Status discovery also arms Coordinator teardown for an active shell.
	rt2 := &hdmiPrShellFakeRuntime{
		fakeRuntime: fakeRuntime{
			health:     protocol.Health{Ready: true},
			reconciled: protocol.Status{State: protocol.StateIdle},
		},
		reply: protocol.HdmiPrShellStatus{Supported: true, Active: true, ScanoutActive: true, ActivePersona: "zx81", CoreRunning: true},
	}
	c2 := agent.New(rt2, time.Second, time.Second)
	c2.Initialize(context.Background())
	if _, apiErr := c2.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "status"}); apiErr != nil {
		t.Fatalf("status error = %v", apiErr)
	}
	if st, apiErr := c2.Stop(context.Background()); apiErr != nil || st.State != protocol.StateIdle || rt2.stopCalls != 1 {
		t.Fatalf("discovered shell stop = (%+v, %v) stopCalls=%d", st, apiErr, rt2.stopCalls)
	}

	// Poisoned failure reconciles coordinator state from runtime.
	rt.reconciled = protocol.Status{State: protocol.StateFailed, Recovery: protocol.RecoveryRebootRequired}
	rt.reply.Poisoned = true
	rt.failErr = &protocol.APIError{Code: protocol.CodeMiSTerUnavailable, Message: "PR swap failed", Phase: "program"}
	if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "stop_to_idle"}); apiErr == nil {
		t.Fatal("expected poisoned stop_to_idle error")
	}
	if st := c.Status(); st.State != protocol.StateFailed || st.Recovery != protocol.RecoveryRebootRequired {
		t.Fatalf("coordinator did not reconcile reboot_required: %+v", st)
	}
}

func testSha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func testDomainDigest(domain string, payload []byte) string {
	h := sha256.New()
	h.Write([]byte(domain))
	h.Write([]byte{0})
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

func makeSyntheticAgentShellArchive(t *testing.T, priv ed25519.PrivateKey) ([]byte, map[string][]byte, string, string) {
	t.Helper()
	const (
		ifaceSHA = "72198f9f9e2b86c4d4c53b582275c1a29f9457d3f63d8f593611642493045209"
		clkSHA   = "b3c7fb4298eef9ea81ed983633dd4eb527fb55423d73d0d605f24129c774ccc6"
		regionID = "0x01000000"
	)
	sourceInputs := map[string]string{
		"boards/de25nano/producers/build_hdmi_pr_shell_package.py": strings.Repeat("a", 64),
		"cores/fes-common/generated/fes_computer.vh":               strings.Repeat("b", 64),
		"boards/de25nano/hdmi_pr_shell/personas_realcore.v":        strings.Repeat("c", 64),
	}
	staticParams := func() map[string]any {
		return map[string]any{
			"clock_reset_sha256":    clkSHA,
			"contract":              "de25-hdmi-pr-shell-v1",
			"device":                "A5EB013BB23BE4SCS",
			"hps_initialization":    "HPS FIRST",
			"interface_sha256":      ifaceSHA,
			"pixel_clock_hz":        74250000,
			"placement":             "X2 Y5 X100 Y49",
			"programming_profile":   "de25-linux-computer-v1",
			"routing":               "X1 Y4 X101 Y50",
			"source_closure_policy": "tracked-source-v1",
			"system_clock_hz":       100000000,
		}
	}
	parameters := staticParams()
	parameters["identity_policy"] = "design-v1"
	parameters["personas"] = "idle,zx81"
	parameters["quartus_version"] = "26.3"
	designParams := staticParams()
	designParams["identity_policy"] = "design-v1"
	designParams["personas"] = "idle,zx81"
	staticShell := map[string]any{
		"format":        1,
		"kind":          "de25-hdmi-pr-static-shell",
		"parameters":    staticParams(),
		"source_inputs": sourceInputs,
		"tools":         map[string]any{"quartus": "26.3"},
	}
	baseFields := map[string]any{
		"format":        2,
		"repository":    "https://github.com/fes-system/fes.git",
		"revision":      strings.Repeat("1", 40),
		"source_path":   "boards/de25nano/producers/build_hdmi_pr_shell_package.py",
		"source_roots":  []string{"boards/de25nano/hdmi_pr_shell"},
		"tools":         map[string]any{"quartus": "26.3"},
		"toolchain":     "quartus",
		"source_inputs": sourceInputs,
		"parameters":    parameters,
	}
	recCanon, _ := json.Marshal(baseFields)
	recDigest := testSha256Hex(append(append([]byte{}, recCanon...), '\n'))
	desObj := map[string]any{
		"format": 2,
		"parameters":    designParams,
		"source_inputs": sourceInputs,
	}
	desCanon, _ := json.Marshal(desObj)
	desDigest := testDomainDigest("fes-design-v1", desCanon)
	buildID := desDigest[:32]
	staticRaw, _ := json.Marshal(staticShell)
	ctrlID, err := hdmiprshell.ControlBuildIDForStaticShell(staticRaw)
	if err != nil {
		t.Fatal(err)
	}
	baseFields["identities"] = map[string]any{"design": desDigest, "record": recDigest}
	biIndented, _ := json.MarshalIndent(baseFields, "", "  ")
	biBytes := append(biIndented, '\n')

	pofHash := strings.Repeat("d", 64)
	rootQDB := strings.Repeat("e", 64)
	shellBytes := []byte("synthetic-shell-core-rbf-bytes")
	shellSHA := testSha256Hex(shellBytes)
	idleBytes := []byte("synthetic-idle-persona-bytes")
	zx81Bytes := []byte("synthetic-zx81-persona-bytes")
	makeSel := func(psha string, hwid uint32) map[string]any {
		return map[string]any{
			"base_sha256":        shellSHA,
			"clock_reset_sha256": clkSHA,
			"control_build_id":   ctrlID,
			"hardware_id":        hwid,
			"interface_sha256":   ifaceSHA,
			"persona_sha256":     psha,
			"pof0_hash":          pofHash,
			"root_qdb_sha256":    rootQDB,
		}
	}
	manifestObj := map[string]any{
		"build_id":            buildID,
		"clock_reset_sha256":  clkSHA,
		"contract":            "de25-hdmi-pr-shell-v1",
		"control_build_id":    ctrlID,
		"csr_offsets":         map[string]any{"fes_pr_bridge_computer": "0x10300", "fes_pr_bridge_win_ctrl": "0x10400", "fes_pr_control": "0x10700"},
		"device":              "A5EB013BB23BE4SCS",
		"format":              2,
		"interface_sha256":    ifaceSHA,
		"kind":                "de25-hdmi-pr-shell-bundle",
		"pof0":                map[string]any{"hash": pofHash, "region_id": regionID},
		"programming_profile": "de25-linux-computer-v1",
		"root_qdb_sha256":     rootQDB,
		"static_shell":        staticShell,
		"shell":               map[string]any{"file": "shell.core.rbf", "sha256": shellSHA, "size": len(shellBytes)},
		"personas": []map[string]any{
			{"core_id": "fes.menu", "file": "persona_idle.rbf", "hardware_id": uint32(0xc0030001), "id": "idle", "selection": makeSel(testSha256Hex(idleBytes), 0xc0030001), "sha256": testSha256Hex(idleBytes), "size": len(idleBytes)},
			{"core_id": "fes.zx81", "file": "persona_zx81.rbf", "hardware_id": uint32(0xc0030002), "id": "zx81", "selection": makeSel(testSha256Hex(zx81Bytes), 0xc0030002), "sha256": testSha256Hex(zx81Bytes), "size": len(zx81Bytes)},
		},
	}
	manCanon, _ := json.Marshal(manifestObj)
	pkgID := testDomainDigest("fes-hdmi-pr-shell-bundle-v1", manCanon)
	manifestObj["package_id"] = pkgID
	manIndented, _ := json.MarshalIndent(manifestObj, "", "  ")
	manBytes := append(manIndented, '\n')
	tsObj := map[string]any{
		"contract":                 "de25-hdmi-pr-shell-v1",
		"format":                   1,
		"package_timing_admission": true,
		"pof0":                     map[string]any{"hash": pofHash, "region_id": regionID},
		"revisions": map[string]any{
			"pr_base_b2":      map[string]any{"pof0": map[string]any{"hash": pofHash, "region_id": regionID}, "sta_negative_rows": 0, "sta_rows": 19, "sta_worst_slack": 0.033, "status": "pass"},
			"persona_idle_b2": map[string]any{"integrity": "OK", "pof0": map[string]any{"hash": pofHash, "region_id": regionID}, "root_partition_reused": true, "sta_negative_rows": 0, "sta_rows": 19, "sta_worst_slack": 0.033, "status": "pass"},
			"persona_zx81_b2": map[string]any{"integrity": "OK", "pof0": map[string]any{"hash": pofHash, "region_id": regionID}, "root_partition_reused": true, "sta_negative_rows": 0, "sta_rows": 19, "sta_worst_slack": 0.015, "status": "pass"},
		},
	}
	tsIndented, _ := json.MarshalIndent(tsObj, "", "  ")
	tsBytes := append(tsIndented, '\n')
	members := map[string][]byte{
		"build-inputs.json":   biBytes,
		"manifest.json":       manBytes,
		"timing-signoff.json": tsBytes,
		"shell.core.rbf":      shellBytes,
		"persona_idle.rbf":    idleBytes,
		"persona_zx81.rbf":    zx81Bytes,
	}
	var keyID string
	if priv != nil {
		pub := priv.Public().(ed25519.PublicKey)
		keyID = hdmiprshell.KeyID(pub)
		biSHA := testSha256Hex(biBytes)
		tsSHA := testSha256Hex(tsBytes)
		sig := ed25519.Sign(priv, hdmiprshell.SigningPayload(pkgID, biSHA, tsSHA))
		sigDoc, _ := json.MarshalIndent(map[string]any{
			"algorithm":             "ed25519",
			"build_inputs_sha256":   biSHA,
			"format":                1,
			"key_id":                keyID,
			"package_id":            pkgID,
			"signature":             base64.StdEncoding.EncodeToString(sig),
			"timing_signoff_sha256": tsSHA,
		}, "", "  ")
		members["signature.json"] = append(sigDoc, '\n')
	}
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for name, content := range members {
		hdr := &tar.Header{Name: name, Mode: 0o444, Size: int64(len(content)), Format: tar.FormatUSTAR}
		if err := tw.WriteHeader(hdr); err != nil {
			t.Fatal(err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatal(err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes(), members, pkgID, keyID
}

func TestHdmiPrShellCoordinatorStoreSelectionAndTrust(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signedTar, _, pkgID, keyID := makeSyntheticAgentShellArchive(t, priv)
	_, unsignedMembers, _, _ := makeSyntheticAgentShellArchive(t, nil)
	_, untrustedMembers, _, _ := makeSyntheticAgentShellArchive(t, otherPriv)

	installedRoot := filepath.Join(t.TempDir(), "installed")
	factoryRoot := filepath.Join(t.TempDir(), "factory")
	store, err := hdmiprshell.OpenStore(installedRoot, factoryRoot, hdmiprshell.VerifyOptions{
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	rt := &hdmiPrShellFakeRuntime{
		fakeRuntime: fakeRuntime{
			health:     protocol.Health{Ready: true},
			reconciled: protocol.Status{State: protocol.StateIdle},
		},
		reply: protocol.HdmiPrShellStatus{Supported: true, PackageID: pkgID, SignatureKeyID: keyID},
	}
	c := agent.New(rt, time.Second, time.Second)
	c.Initialize(context.Background())
	verifyOpts := hdmiprshell.VerifyOptions{
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
	}
	c.SetHdmiPrShellStore(store, verifyOpts)

	// Empty start fails when nothing is selected.
	if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start"}); apiErr == nil || apiErr.Code != protocol.CodeHdmiPrShellNotFound {
		t.Fatalf("unselected start err = %v, want HDMI_PR_SHELL_NOT_FOUND", apiErr)
	}

	// Direct bundle_path to unsigned or untrusted bundle fails closed before runtime dispatch.
	writeDir := func(name string, members map[string][]byte) string {
		dir := filepath.Join(t.TempDir(), name)
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
		for k, v := range members {
			if err := os.WriteFile(filepath.Join(dir, k), v, 0o444); err != nil {
				t.Fatal(err)
			}
		}
		return dir
	}
	if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", BundlePath: writeDir("unsigned", unsignedMembers)}); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("unsigned bundle err = %v, want BAD_REQUEST", apiErr)
	}
	if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", BundlePath: writeDir("untrusted", untrustedMembers)}); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("untrusted bundle err = %v, want BAD_REQUEST", apiErr)
	}
	if len(rt.calls) != 0 {
		t.Fatalf("expected runtime not called on rejected bundles, got %d calls", len(rt.calls))
	}

	// Install & select signed bundle -> empty start auto-resolves bundle_path & package_id.
	if _, created, err := store.Install(context.Background(), int64(len(signedTar)), bytes.NewReader(signedTar)); err != nil || !created {
		t.Fatalf("install failed: created=%v err=%v", created, err)
	}
	if _, err := store.Select(context.Background(), pkgID); err != nil {
		t.Fatal(err)
	}
	got, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start"})
	if apiErr != nil || !got.Active || got.PackageID != pkgID {
		t.Fatalf("empty-args start = (%+v, %v)", got, apiErr)
	}
	if len(rt.calls) != 1 || rt.calls[0].BundlePath == "" || rt.calls[0].PackageID != pkgID {
		t.Fatalf("unexpected resolved start request: %+v", rt.calls)
	}
	if active := c.ActiveHdmiPrShellPackageID(); active != pkgID {
		t.Fatalf("ActiveHdmiPrShellPackageID = %q, want %q", active, pkgID)
	}

	// Stop clears active package tracking.
	if _, apiErr := c.Stop(context.Background()); apiErr != nil {
		t.Fatal(apiErr)
	}
	if active := c.ActiveHdmiPrShellPackageID(); active != "" {
		t.Fatalf("ActiveHdmiPrShellPackageID after Stop = %q, want empty", active)
	}

	// Explicit package_id resolves bundle_path too.
	got, apiErr = c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", PackageID: pkgID})
	if apiErr != nil || len(rt.calls) != 2 || rt.calls[1].BundlePath != rt.calls[0].BundlePath {
		t.Fatalf("package_id start = (%+v, %v) calls=%+v", got, apiErr, rt.calls)
	}

	// Nil store still preserves signature enforcement on explicit bundle_path and fails package_id cleanly.
	rtNil := &hdmiPrShellFakeRuntime{
		fakeRuntime: fakeRuntime{health: protocol.Health{Ready: true}, reconciled: protocol.Status{State: protocol.StateIdle}},
		reply:       protocol.HdmiPrShellStatus{Supported: true},
	}
	cNil := agent.New(rtNil, time.Second, time.Second)
	cNil.Initialize(context.Background())
	cNil.SetHdmiPrShellStore(nil, verifyOpts)
	if _, apiErr := cNil.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", BundlePath: writeDir("unsigned-nil-store", unsignedMembers)}); apiErr == nil || apiErr.Code != protocol.CodeBadRequest {
		t.Fatalf("nil-store unsigned bundle err = %v, want BAD_REQUEST", apiErr)
	}
	if _, apiErr := cNil.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", PackageID: pkgID}); apiErr == nil || apiErr.Code != protocol.CodeHdmiPrShellStoreUnavailable {
		t.Fatalf("nil-store package_id err = %v, want HDMI_PR_SHELL_STORE_UNAVAILABLE", apiErr)
	}
	if len(rtNil.calls) != 0 {
		t.Fatalf("expected runtime not called when nil-store policy refuses, got %d calls", len(rtNil.calls))
	}
}

func TestHdmiPrShellCoordinatorActivePersonaReconcile(t *testing.T) {
	pkgID := strings.Repeat("d", 64)
	rt := &hdmiPrShellFakeRuntime{
		fakeRuntime:    fakeRuntime{health: protocol.Health{Ready: true}, reconciled: protocol.Status{State: protocol.StateIdle}},
		reply:          protocol.HdmiPrShellStatus{Supported: true, PackageID: pkgID},
		syncReconcile:  true,
		reconcilePkgID: pkgID,
	}
	c := agent.New(rt, time.Second, time.Second)
	c.Initialize(context.Background())

	if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", BundlePath: "/tmp/pr-shell"}); apiErr != nil {
		t.Fatal(apiErr)
	}
	if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "switch", Persona: "zx81"}); apiErr != nil {
		t.Fatal(apiErr)
	}
	st := c.Status()
	if st.State != protocol.StateActive || st.CorePackage == nil || st.CorePackage.Generation != 1 ||
		st.CorePackage.PackageID != pkgID || st.ObservedCore == nil || *st.ObservedCore != "fes.zx81" ||
		st.System == nil || *st.System != protocol.System("zx81") {
		t.Fatalf("status after switch zx81 = %+v", st)
	}
	// Starting a fresh shell while a PR persona is active must still fail busy,
	// whereas switching to another persona or stopping to idle succeeds cleanly.
	if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", BundlePath: "/tmp/pr-shell"}); apiErr == nil || apiErr.Code != protocol.CodeBusy {
		t.Fatalf("start while persona active err = %v, want BUSY", apiErr)
	}
	if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "switch", Persona: "486sx", RequiresHpsWindow: true}); apiErr != nil {
		t.Fatal(apiErr)
	}
	if st = c.Status(); st.State != protocol.StateActive || st.CorePackage == nil ||
		st.CorePackage.Generation != 2 || st.ObservedCore == nil || *st.ObservedCore != "fes.486sx" {
		t.Fatalf("status after switch 486sx = %+v", st)
	}
	if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "stop_to_idle"}); apiErr != nil {
		t.Fatal(apiErr)
	}
	if st = c.Status(); st.State != protocol.StateIdle {
		t.Fatalf("status after stop_to_idle = %+v, want idle", st)
	}
}

func TestHdmiPrShellCoordinatorRediscoversActivePersonaAfterRestart(t *testing.T) {
	pkgID := strings.Repeat("e", 64)
	activeStatus := func(profile string) protocol.Status {
		sys := protocol.System("zx81")
		core := "fes.zx81"
		return protocol.Status{
			State:        protocol.StateActive,
			System:       &sys,
			ExpectedCore: &core,
			ObservedCore: &core,
			Development:  true,
			CorePackage: &protocol.CorePackageStatus{
				PackageID:          pkgID,
				ProgrammingProfile: profile,
				Generation:         1,
			},
		}
	}

	// 1. Reconciled StateActive carrying de25-hdmi-pr-shell-v1 restores shell state on Initialize.
	for _, action := range []string{"switch", "stop_to_idle", "shutdown"} {
		rt := &hdmiPrShellFakeRuntime{
			fakeRuntime:    fakeRuntime{health: protocol.Health{Ready: true}, reconciled: activeStatus("de25-hdmi-pr-shell-v1")},
			reply:          protocol.HdmiPrShellStatus{Supported: true, PackageID: pkgID},
			syncReconcile:  true,
			reconcilePkgID: pkgID,
		}
		c := agent.New(rt, time.Second, time.Second)
		c.Initialize(context.Background())
		if gotPkg := c.ActiveHdmiPrShellPackageID(); gotPkg != pkgID {
			t.Fatalf("(%s) ActiveHdmiPrShellPackageID = %q, want %q", action, gotPkg, pkgID)
		}
		if _, apiErr := c.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "start", BundlePath: "/tmp/pr-shell"}); apiErr == nil || apiErr.Code != protocol.CodeBusy {
			t.Fatalf("(%s) start while active err = %v, want BUSY", action, apiErr)
		}
		req := protocol.HdmiPrShellRequest{Action: action}
		if action == "switch" {
			req.Persona = "486sx"
			req.RequiresHpsWindow = true
		}
		if _, apiErr := c.HdmiPrShell(context.Background(), req); apiErr != nil {
			t.Fatalf("(%s) after restart failed: %v", action, apiErr)
		}
		if len(rt.calls) != 1 || rt.calls[0].Action != action {
			t.Fatalf("(%s) calls = %+v, want single %s without extra status probe", action, rt.calls, action)
		}
	}

	// 2. Reconciled StateActive without ProgrammingProfile probes runtime status before allowing transition.
	rtProbeActive := &hdmiPrShellFakeRuntime{
		fakeRuntime:    fakeRuntime{health: protocol.Health{Ready: true}, reconciled: activeStatus("")},
		reply:          protocol.HdmiPrShellStatus{Supported: true, Active: true, ScanoutActive: true, ActivePersona: "zx81", CoreRunning: true, PackageID: pkgID},
		syncReconcile:  true,
		reconcilePkgID: pkgID,
	}
	cProbeActive := agent.New(rtProbeActive, time.Second, time.Second)
	cProbeActive.Initialize(context.Background())
	if _, apiErr := cProbeActive.HdmiPrShell(context.Background(), protocol.HdmiPrShellRequest{Action: "switch", Persona: "486sx", RequiresHpsWindow: true}); apiErr != nil {
		t.Fatalf("switch via runtime status probe failed: %v", apiErr)
	}
	if len(rtProbeActive.calls) != 2 || rtProbeActive.calls[0].Action != "status" || rtProbeActive.calls[1].Action != "switch" {
		t.Fatalf("calls = %+v, want [status, switch]", rtProbeActive.calls)
	}
	if gotPkg := cProbeActive.ActiveHdmiPrShellPackageID(); gotPkg != pkgID {
		t.Fatalf("ActiveHdmiPrShellPackageID after probe = %q, want %q", gotPkg, pkgID)
	}

	// 3. Ordinary Tier 2 active core probes status, sees Active: false, and returns BUSY.
	rtTier2 := &hdmiPrShellFakeRuntime{
		fakeRuntime: fakeRuntime{health: protocol.Health{Ready: true}, reconciled: activeStatus("de25-linux-computer-v1")},
		reply:       protocol.HdmiPrShellStatus{Supported: true, Active: false},
	}
	cTier2 := agent.New(rtTier2, time.Second, time.Second)
	cTier2.Initialize(context.Background())
	for i, action := range []string{"switch", "stop_to_idle", "shutdown"} {
		req := protocol.HdmiPrShellRequest{Action: action}
		if action == "switch" {
			req.Persona = "zx81"
		}
		if _, apiErr := cTier2.HdmiPrShell(context.Background(), req); apiErr == nil || apiErr.Code != protocol.CodeBusy {
			t.Fatalf("tier2 %s err = %v, want BUSY", action, apiErr)
		}
		if len(rtTier2.calls) != i+1 || rtTier2.calls[i].Action != "status" {
			t.Fatalf("tier2 %s calls = %+v, want only status probe", action, rtTier2.calls)
		}
	}
}
