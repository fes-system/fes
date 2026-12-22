package httpapi_test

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
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/fes-system/fes/sources/software/internal/hdmiprshell"
	"github.com/fes-system/fes/sources/software/internal/httpapi"
	"github.com/fes-system/fes/sources/software/internal/kitlease"
	"github.com/fes-system/fes/sources/software/protocol"
)

type hdmiPrShellHTTPController struct {
	fakeDevelopmentController
	calls     int
	last      protocol.HdmiPrShellRequest
	admitted  bool
	activePkg string
}

func (c *hdmiPrShellHTTPController) Health(v string) protocol.Health {
	return (&fakeController{}).Health(v)
}

func (c *hdmiPrShellHTTPController) Status() protocol.Status {
	return (&fakeController{}).Status()
}

func (c *hdmiPrShellHTTPController) Stop(ctx context.Context) (protocol.Status, *protocol.APIError) {
	return (&fakeController{}).Stop(ctx)
}

func (c *hdmiPrShellHTTPController) ActiveHdmiPrShellPackageID() string {
	return c.activePkg
}

func (c *hdmiPrShellHTTPController) HdmiPrShell(ctx context.Context, req protocol.HdmiPrShellRequest) (protocol.HdmiPrShellStatus, *protocol.APIError) {
	c.calls++
	c.admitted = kitlease.Admitted(ctx)
	c.last = req
	out := protocol.HdmiPrShellStatus{Supported: true}
	switch req.Action {
	case "start":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = "idle"
	case "switch":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = req.Persona
		out.WindowOpen = req.RequiresHpsWindow
		out.CoreRunning = true
	case "stop_to_idle":
		out.Active = true
		out.ScanoutActive = true
		out.ActivePersona = "idle"
	}
	return out, nil
}

func TestHdmiPrShellRouteRequiresLeaseForMutationsAndAllowsReadOnlyStatus(t *testing.T) {
	manager := kitlease.New(time.Minute, func(context.Context) error { return nil })
	defer manager.Close()
	grant := claimKit(t, manager)
	c := &hdmiPrShellHTTPController{}
	handler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithDevelopment(c), httpapi.WithKitLease(manager))

	statusReq := httptest.NewRequest(http.MethodGet, "/v1/session/hdmi-pr-shell", nil)
	statusReq.Header.Set("Authorization", "Bearer bearer")
	statusRec := httptest.NewRecorder()
	handler.ServeHTTP(statusRec, statusReq)
	if statusRec.Code != http.StatusOK || c.calls != 1 || c.last.Action != "status" {
		t.Fatalf("GET status=%d calls=%d body=%s", statusRec.Code, c.calls, statusRec.Body)
	}

	for _, tc := range []struct {
		body, lease string
		want        int
	}{
		{`{"action":"start","bundle_path":"/tmp/pr-shell"}`, "", http.StatusForbidden},
		{`{}`, grant.Token, http.StatusBadRequest},
		{`{"action":"status"}`, grant.Token, http.StatusBadRequest},
		{`{"action":"start","bundle_path":"relative"}`, grant.Token, http.StatusBadRequest},
		{`{"action":"switch","persona":"bad persona"}`, grant.Token, http.StatusBadRequest},
		{`{"action":"shutdown","unknown":1}`, grant.Token, http.StatusBadRequest},
		{`{"action":"start","bundle_path":"/tmp/pr-shell"}`, grant.Token, http.StatusOK},
		{`{"action":"switch","persona":"486sx","requires_hps_window":true}`, grant.Token, http.StatusOK},
		{`{"action":"stop_to_idle"}`, grant.Token, http.StatusOK},
		{`{"action":"shutdown"}`, grant.Token, http.StatusOK},
	} {
		r := httptest.NewRequest(http.MethodPost, "/v1/session/hdmi-pr-shell", strings.NewReader(tc.body))
		r.Header.Set("Authorization", "Bearer bearer")
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set(httpapi.KitLeaseHeader, tc.lease)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, r)
		if w.Code != tc.want {
			t.Fatalf("body=%s status=%d want=%d response=%s", tc.body, w.Code, tc.want, w.Body)
		}
	}
	if c.calls != 5 || c.last.Action != "shutdown" || !c.admitted {
		t.Fatalf("calls=%d last=%+v admitted=%v", c.calls, c.last, c.admitted)
	}
}

func httpSha256Hex(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}

func httpDomainDigest(domain string, payload []byte) string {
	h := sha256.New()
	h.Write([]byte(domain))
	h.Write([]byte{0})
	h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

func makeSyntheticHTTPArchive(t *testing.T, priv ed25519.PrivateKey) ([]byte, string, string) {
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
	recDigest := httpSha256Hex(append(append([]byte{}, recCanon...), '\n'))
	desObj := map[string]any{
		"format": 2,
		"parameters":    designParams,
		"source_inputs": sourceInputs,
	}
	desCanon, _ := json.Marshal(desObj)
	desDigest := httpDomainDigest("fes-design-v1", desCanon)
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
	shellSHA := httpSha256Hex(shellBytes)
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
			{"core_id": "fes.menu", "file": "persona_idle.rbf", "hardware_id": uint32(0xc0030001), "id": "idle", "selection": makeSel(httpSha256Hex(idleBytes), 0xc0030001), "sha256": httpSha256Hex(idleBytes), "size": len(idleBytes)},
			{"core_id": "fes.zx81", "file": "persona_zx81.rbf", "hardware_id": uint32(0xc0030002), "id": "zx81", "selection": makeSel(httpSha256Hex(zx81Bytes), 0xc0030002), "sha256": httpSha256Hex(zx81Bytes), "size": len(zx81Bytes)},
		},
	}
	manCanon, _ := json.Marshal(manifestObj)
	pkgID := httpDomainDigest("fes-hdmi-pr-shell-bundle-v1", manCanon)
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
		biSHA := httpSha256Hex(biBytes)
		tsSHA := httpSha256Hex(tsBytes)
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
	return buf.Bytes(), pkgID, keyID
}

func TestHdmiPrShellStoreHTTPFlowAndConflictGuards(t *testing.T) {
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	_, otherPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signedTar, pkgID, keyID := makeSyntheticHTTPArchive(t, priv)
	unsignedTar, _, _ := makeSyntheticHTTPArchive(t, nil)
	untrustedTar, _, _ := makeSyntheticHTTPArchive(t, otherPriv)

	store, err := hdmiprshell.OpenStore(filepath.Join(t.TempDir(), "installed"), filepath.Join(t.TempDir(), "factory"), hdmiprshell.VerifyOptions{
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	c := &hdmiPrShellHTTPController{}
	handler := httpapi.New(c, "bearer", "test", nil, httpapi.WithDevelopment(c), httpapi.WithHdmiPrShellStore(store))

	// Nil store fails closed with 503.
	nilHandler := httpapi.New(&fakeController{}, "bearer", "test", nil, httpapi.WithHdmiPrShellStore(nil))
	rNil := httptest.NewRequest(http.MethodGet, "/v1/hdmi-pr-shells", nil)
	rNil.Header.Set("Authorization", "Bearer bearer")
	wNil := httptest.NewRecorder()
	nilHandler.ServeHTTP(wNil, rNil)
	if wNil.Code != http.StatusServiceUnavailable {
		t.Fatalf("nil store status=%d body=%s", wNil.Code, wNil.Body)
	}

	// Unsigned and wrong-key uploads fail closed with 400.
	for name, body := range map[string][]byte{"unsigned": unsignedTar, "untrusted": untrustedTar} {
		req := httptest.NewRequest(http.MethodPost, "/v1/hdmi-pr-shells", bytes.NewReader(body))
		req.Header.Set("Authorization", "Bearer bearer")
		req.Header.Set("Content-Type", "application/octet-stream")
		req.ContentLength = int64(len(body))
		rec := httptest.NewRecorder()
		handler.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("%s install status=%d want 400 body=%s", name, rec.Code, rec.Body)
		}
	}

	// Signed upload returns 201 Created; repeat returns 200 OK.
	reqInstall := httptest.NewRequest(http.MethodPost, "/v1/hdmi-pr-shells", bytes.NewReader(signedTar))
	reqInstall.Header.Set("Authorization", "Bearer bearer")
	reqInstall.Header.Set("Content-Type", "application/octet-stream")
	reqInstall.ContentLength = int64(len(signedTar))
	recInstall := httptest.NewRecorder()
	handler.ServeHTTP(recInstall, reqInstall)
	if recInstall.Code != http.StatusCreated {
		t.Fatalf("install status=%d want 201 body=%s", recInstall.Code, recInstall.Body)
	}
	var inst protocol.KitHdmiPrShellInstall
	if err := json.Unmarshal(recInstall.Body.Bytes(), &inst); err != nil || !inst.Created || !inst.Bundle.Signed || inst.Bundle.SignatureKeyID != keyID {
		t.Fatalf("unexpected install response: %s err=%v", recInstall.Body.String(), err)
	}

	// List shows installed bundle + trusted key ID.
	reqList := httptest.NewRequest(http.MethodGet, "/v1/hdmi-pr-shells", nil)
	reqList.Header.Set("Authorization", "Bearer bearer")
	recList := httptest.NewRecorder()
	handler.ServeHTTP(recList, reqList)
	if recList.Code != http.StatusOK {
		t.Fatalf("list status=%d body=%s", recList.Code, recList.Body)
	}
	var inv protocol.KitHdmiPrShellInventory
	if err := json.Unmarshal(recList.Body.Bytes(), &inv); err != nil || len(inv.Bundles) != 1 || !inv.RequireSignature || len(inv.TrustedKeyIDs) != 1 {
		t.Fatalf("unexpected inventory: %s err=%v", recList.Body.String(), err)
	}

	// Delete while active (even if not yet selected) returns 409 HDMI_PR_SHELL_IN_USE.
	c.activePkg = pkgID
	reqDelActive := httptest.NewRequest(http.MethodDelete, "/v1/hdmi-pr-shells/"+pkgID, nil)
	reqDelActive.Header.Set("Authorization", "Bearer bearer")
	recDelActive := httptest.NewRecorder()
	handler.ServeHTTP(recDelActive, reqDelActive)
	if recDelActive.Code != http.StatusConflict || !strings.Contains(recDelActive.Body.String(), string(protocol.CodeHdmiPrShellInUse)) {
		t.Fatalf("delete active status=%d body=%s", recDelActive.Code, recDelActive.Body)
	}
	c.activePkg = ""

	// Select returns 200; delete while selected returns 409 HDMI_PR_SHELL_SELECTED.
	reqSel := httptest.NewRequest(http.MethodPut, "/v1/hdmi-pr-shells/selection", strings.NewReader(`{"package_id":"`+pkgID+`"}`))
	reqSel.Header.Set("Authorization", "Bearer bearer")
	reqSel.Header.Set("Content-Type", "application/json")
	recSel := httptest.NewRecorder()
	handler.ServeHTTP(recSel, reqSel)
	if recSel.Code != http.StatusOK {
		t.Fatalf("select status=%d body=%s", recSel.Code, recSel.Body)
	}
	reqDelSel := httptest.NewRequest(http.MethodDelete, "/v1/hdmi-pr-shells/"+pkgID, nil)
	reqDelSel.Header.Set("Authorization", "Bearer bearer")
	recDelSel := httptest.NewRecorder()
	handler.ServeHTTP(recDelSel, reqDelSel)
	if recDelSel.Code != http.StatusConflict || !strings.Contains(recDelSel.Body.String(), string(protocol.CodeHdmiPrShellSelected)) {
		t.Fatalf("delete selected status=%d body=%s", recDelSel.Code, recDelSel.Body)
	}
}
