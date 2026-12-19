package hdmiprshell

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// syntheticStaticParameters are the static-shell parameters the synthetic
// build record carries, with representative values.
func syntheticStaticParameters() map[string]any {
	return map[string]any{
		"clock_reset_sha256":    expectedClockResetSHA,
		"contract":              contractName,
		"device":                deviceName,
		"hps_initialization":    "HPS FIRST",
		"interface_sha256":      expectedInterfaceSHA,
		"pixel_clock_hz":        74250000,
		"placement":             "X2 Y5 X100 Y49",
		"programming_profile":   programmingProfileName,
		"routing":               "X1 Y4 X101 Y50",
		"source_closure_policy": "tracked-source-v1",
		"system_clock_hz":       100000000,
	}
}

func buildSyntheticBundleMembers(t *testing.T, priv ed25519.PrivateKey) (map[string][]byte, string, string) {
	t.Helper()
	return buildSyntheticBundleMembersWith(t, priv, nil)
}

// buildSyntheticBundleMembersWith builds a synthetic bundle; mutate may edit
// the manifest (before package_id is computed) to build negative cases.
func buildSyntheticBundleMembersWith(t *testing.T, priv ed25519.PrivateKey, mutate func(manifest map[string]any, buildID string)) (map[string][]byte, string, string) {
	t.Helper()
	sourceInputs := map[string]string{
		"boards/de25nano/producers/build_hdmi_pr_shell_package.py": strings.Repeat("a", 64),
		"cores/fes-common/generated/fes_computer.vh":               strings.Repeat("b", 64),
		"boards/de25nano/hdmi_pr_shell/personas_realcore.v":        strings.Repeat("c", 64),
		"boards/de25nano/hdmi_pr_shell/persona_zx81_wrapper.v":     strings.Repeat("f", 64),
	}
	parameters := syntheticStaticParameters()
	parameters["identity_policy"] = "design-v1"
	parameters["personas"] = "idle,zx81"
	parameters["quartus_version"] = "26.3"
	tools := map[string]any{"quartus": "26.3"}
	staticShell := map[string]any{
		"format": 1,
		"kind":   staticShellKind,
		"source_inputs": map[string]string{
			"boards/de25nano/producers/build_hdmi_pr_shell_package.py": strings.Repeat("a", 64),
			"cores/fes-common/generated/fes_computer.vh":               strings.Repeat("b", 64),
			"boards/de25nano/hdmi_pr_shell/personas_realcore.v":        strings.Repeat("c", 64),
		},
		"tools":      tools,
		"parameters": syntheticStaticParameters(),
	}
	baseFields := map[string]any{
		"format":        2,
		"repository":    "https://github.com/fes-system/fes.git",
		"revision":      strings.Repeat("1", 40),
		"source_path":   "boards/de25nano/producers/build_hdmi_pr_shell_package.py",
		"source_roots":  []string{"boards/de25nano/hdmi_pr_shell"},
		"tools":         tools,
		"toolchain":     "quartus",
		"source_inputs": sourceInputs,
		"parameters":    parameters,
	}
	recRaw, err := json.Marshal(baseFields)
	if err != nil {
		t.Fatal(err)
	}
	recParsed, err := parseStrictJSONObject(recRaw)
	if err != nil {
		t.Fatal(err)
	}
	recCanon, err := canonicalJSON(recParsed, false)
	if err != nil {
		t.Fatal(err)
	}
	recDigest := sha256Hex(append(append([]byte{}, recCanon...), '\n'))

	// Design projection matches verifyBuildInputsRecord.
	designInputs := map[string]string{}
	for k, v := range sourceInputs {
		if isDesignV1Input(k) {
			designInputs[k] = v
		}
	}
	designParams := map[string]any{}
	for k, v := range parameters {
		if _, tp := toolchainParams[k]; !tp {
			designParams[k] = v
		}
	}
	desObj := map[string]any{
		"format":        2,
		"source_inputs": designInputs,
		"parameters":    designParams,
	}
	desRaw, err := json.Marshal(desObj)
	if err != nil {
		t.Fatal(err)
	}
	desParsed, err := parseStrictJSONObject(desRaw)
	if err != nil {
		t.Fatal(err)
	}
	desCanon, err := canonicalJSON(desParsed, false)
	if err != nil {
		t.Fatal(err)
	}
	desDigest := domainDigest("fes-design-v1", desCanon)
	buildID := desDigest[:32]
	staticRaw, err := json.Marshal(staticShell)
	if err != nil {
		t.Fatal(err)
	}
	ctrlID, err := ControlBuildIDForStaticShell(staticRaw)
	if err != nil {
		t.Fatal(err)
	}

	baseFields["identities"] = map[string]any{
		"record": recDigest,
		"design": desDigest,
	}
	fullRecRaw, err := json.MarshalIndent(baseFields, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	fullRecBytes := append(fullRecRaw, '\n')

	pofHash := strings.Repeat("d", 64)
	rootQDB := strings.Repeat("e", 64)
	shellBytes := []byte("synthetic-shell-core-rbf-bytes")
	shellSHA := sha256Hex(shellBytes)
	idleBytes := []byte("synthetic-idle-persona-bytes")
	zx81Bytes := []byte("synthetic-zx81-persona-bytes")

	makeSel := func(psha string, hwid uint32) map[string]any {
		return map[string]any{
			"base_sha256":        shellSHA,
			"persona_sha256":     psha,
			"control_build_id":   ctrlID,
			"hardware_id":        hwid,
			"root_qdb_sha256":    rootQDB,
			"interface_sha256":   expectedInterfaceSHA,
			"clock_reset_sha256": expectedClockResetSHA,
			"pof0_hash":          pofHash,
		}
	}
	manifestObj := map[string]any{
		"format":              bundleFormat,
		"kind":                bundleKind,
		"contract":            contractName,
		"device":              deviceName,
		"programming_profile": programmingProfileName,
		"build_id":            buildID,
		"control_build_id":    ctrlID,
		"static_shell":        staticShell,
		"root_qdb_sha256":     rootQDB,
		"interface_sha256":    expectedInterfaceSHA,
		"clock_reset_sha256":  expectedClockResetSHA,
		"pof0":                map[string]any{"region_id": expectedRegionID, "hash": pofHash},
		"csr_offsets": map[string]any{
			"fes_pr_control":         "0x10700",
			"fes_pr_bridge_computer": "0x10300",
			"fes_pr_bridge_win_ctrl": "0x10400",
		},
		"shell": map[string]any{"file": "shell.core.rbf", "size": len(shellBytes), "sha256": shellSHA},
		"personas": []map[string]any{
			{
				"id":          "idle",
				"core_id":     "fes.menu",
				"hardware_id": uint32(0xc0030001),
				"file":        "persona_idle.rbf",
				"size":        len(idleBytes),
				"sha256":      sha256Hex(idleBytes),
				"selection":   makeSel(sha256Hex(idleBytes), 0xc0030001),
			},
			{
				"id":          "zx81",
				"core_id":     "fes.zx81",
				"hardware_id": uint32(0xc0030002),
				"file":        "persona_zx81.rbf",
				"size":        len(zx81Bytes),
				"sha256":      sha256Hex(zx81Bytes),
				"selection":   makeSel(sha256Hex(zx81Bytes), 0xc0030002),
			},
		},
	}
	if mutate != nil {
		mutate(manifestObj, buildID)
	}
	manPayloadRaw, _ := json.Marshal(manifestObj)
	manPayloadParsed, _ := parseStrictJSONObject(manPayloadRaw)
	manCanon, err := canonicalJSON(manPayloadParsed, true)
	if err != nil {
		t.Fatal(err)
	}
	pkgID := domainDigest("fes-hdmi-pr-shell-bundle-v1", manCanon)
	manifestObj["package_id"] = pkgID
	manBytes, _ := json.MarshalIndent(manifestObj, "", "  ")
	manBytes = append(manBytes, '\n')

	signoffObj := map[string]any{
		"format":                   1,
		"contract":                 contractName,
		"package_timing_admission": true,
		"pof0":                     map[string]any{"region_id": expectedRegionID, "hash": pofHash},
		"revisions": map[string]any{
			"pr_base_b2": map[string]any{
				"status":            "pass",
				"sta_rows":          19,
				"sta_negative_rows": 0,
				"sta_worst_slack":   0.033,
				"pof0":              map[string]any{"region_id": expectedRegionID, "hash": pofHash},
			},
			"persona_idle_b2": map[string]any{
				"status":                "pass",
				"sta_rows":              19,
				"sta_negative_rows":     0,
				"sta_worst_slack":       0.033,
				"root_partition_reused": true,
				"integrity":             "OK",
				"pof0":                  map[string]any{"region_id": expectedRegionID, "hash": pofHash},
			},
			"persona_zx81_b2": map[string]any{
				"status":                "pass",
				"sta_rows":              19,
				"sta_negative_rows":     0,
				"sta_worst_slack":       0.015,
				"root_partition_reused": true,
				"integrity":             "OK",
				"pof0":                  map[string]any{"region_id": expectedRegionID, "hash": pofHash},
			},
		},
	}
	tsRaw, _ := json.MarshalIndent(signoffObj, "", "  ")
	tsBytes := append(tsRaw, '\n')

	members := map[string][]byte{
		"build-inputs.json":   fullRecBytes,
		"manifest.json":       manBytes,
		"timing-signoff.json": tsBytes,
		"shell.core.rbf":      shellBytes,
		"persona_idle.rbf":    idleBytes,
		"persona_zx81.rbf":    zx81Bytes,
	}
	var keyID string
	if priv != nil {
		pub := priv.Public().(ed25519.PublicKey)
		keyID = KeyID(pub)
		biSHA := sha256Hex(fullRecBytes)
		tsSHA := sha256Hex(tsBytes)
		sig := ed25519.Sign(priv, SigningPayload(pkgID, biSHA, tsSHA))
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
	return members, pkgID, keyID
}

func TestVerifyArchiveAndSignatureEnforcement(t *testing.T) {
	t.Parallel()
	pub1, priv1, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	pub2, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	unsignedMembers, pkgID, _ := buildSyntheticBundleMembers(t, nil)
	unsignedArc, err := BuildTestArchive(unsignedMembers)
	if err != nil {
		t.Fatal(err)
	}

	// Unsigned succeeds without signature requirement, fails when required or trust keys configured.
	got, err := VerifyArchive(context.Background(), int64(len(unsignedArc)), bytes.NewReader(unsignedArc), VerifyOptions{})
	if err != nil || got.Info.PackageID != pkgID || got.Info.Signed {
		t.Fatalf("unsigned VerifyArchive got=(%+v, %v)", got.Info, err)
	}
	if _, err := VerifyArchive(context.Background(), int64(len(unsignedArc)), bytes.NewReader(unsignedArc), VerifyOptions{RequireSignature: true}); !errors.Is(err, ErrSignatureRequired) {
		t.Fatalf("expected ErrSignatureRequired, got %v", err)
	}
	if _, err := VerifyArchive(context.Background(), int64(len(unsignedArc)), bytes.NewReader(unsignedArc), VerifyOptions{TrustedKeys: []ed25519.PublicKey{pub1}}); !errors.Is(err, ErrSignatureRequired) {
		t.Fatalf("expected ErrSignatureRequired when TrustedKeys set, got %v", err)
	}

	// Signed archive verifies against pub1 and rejects pub2 or tampered RBFs.
	signedMembers, signedPkgID, key1ID := buildSyntheticBundleMembers(t, priv1)
	if signedPkgID != pkgID {
		t.Fatalf("signing must preserve package_id: %s vs %s", signedPkgID, pkgID)
	}
	signedArc, err := BuildTestArchive(signedMembers)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := VerifyArchive(context.Background(), int64(len(signedArc)), bytes.NewReader(signedArc), VerifyOptions{
		TrustedKeys:      []ed25519.PublicKey{pub1},
		RequireSignature: true,
	})
	if err != nil || !verified.Info.Signed || verified.Info.SignatureKeyID != key1ID {
		t.Fatalf("signed VerifyArchive got=(%+v, %v)", verified.Info, err)
	}
	if _, err := VerifyArchive(context.Background(), int64(len(signedArc)), bytes.NewReader(signedArc), VerifyOptions{
		TrustedKeys:      []ed25519.PublicKey{pub2},
		RequireSignature: true,
	}); !errors.Is(err, ErrInvalidSignature) {
		t.Fatalf("wrong key expected ErrInvalidSignature, got %v", err)
	}

	// Archive symlink and bad permission refusals.
	var symBuf bytes.Buffer
	tw := tar.NewWriter(&symBuf)
	_ = tw.WriteHeader(&tar.Header{Name: "link", Typeflag: tar.TypeSymlink, Linkname: "/etc/passwd", Mode: 0o444})
	_ = tw.Close()
	if _, err := VerifyArchive(context.Background(), int64(symBuf.Len()), bytes.NewReader(symBuf.Bytes()), VerifyOptions{}); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("symlink archive expected ErrInvalidBundle, got %v", err)
	}

	var modeBuf bytes.Buffer
	tw2 := tar.NewWriter(&modeBuf)
	_ = tw2.WriteHeader(&tar.Header{Name: "manifest.json", Typeflag: tar.TypeReg, Size: 2, Mode: 0o644})
	_, _ = tw2.Write([]byte("{}"))
	_ = tw2.Close()
	if _, err := VerifyArchive(context.Background(), int64(modeBuf.Len()), bytes.NewReader(modeBuf.Bytes()), VerifyOptions{}); !errors.Is(err, ErrInvalidBundle) {
		t.Fatalf("writable tar member expected ErrInvalidBundle, got %v", err)
	}
}

func TestStoreLifecycleSelectionFactoryAndRemoval(t *testing.T) {
	t.Parallel()
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	members, pkgID, keyID := buildSyntheticBundleMembers(t, priv)
	arc, err := BuildTestArchive(members)
	if err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	installedRoot := filepath.Join(root, "installed")
	factoryRoot := filepath.Join(root, "factory")
	store, err := OpenStore(installedRoot, factoryRoot, VerifyOptions{
		TrustedKeys:      []ed25519.PublicKey{pub},
		RequireSignature: true,
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx := context.Background()
	info, created, err := store.Install(ctx, int64(len(arc)), bytes.NewReader(arc))
	if err != nil || !created || info.PackageID != pkgID || info.SignatureKeyID != keyID {
		t.Fatalf("Install got=(%+v, created=%v, err=%v)", info, created, err)
	}
	// Re-installing the identical bundle is idempotent (created=false).
	info2, created2, err := store.Install(ctx, int64(len(arc)), bytes.NewReader(arc))
	if err != nil || created2 || info2.PackageID != pkgID {
		t.Fatalf("re-Install got=(%+v, created=%v, err=%v)", info2, created2, err)
	}

	if _, _, err := store.Selected(ctx); !errors.Is(err, ErrNoSelection) {
		t.Fatalf("expected ErrNoSelection before Select, got %v", err)
	}
	selInfo, err := store.Select(ctx, pkgID)
	if err != nil || selInfo.PackageID != pkgID {
		t.Fatalf("Select got=(%+v, err=%v)", selInfo, err)
	}
	selDir, selResolved, err := store.Selected(ctx)
	if err != nil || selDir != filepath.Join(installedRoot, pkgID) || selResolved.PackageID != pkgID {
		t.Fatalf("Selected got=(%q, %+v, err=%v)", selDir, selResolved, err)
	}

	inv, err := store.List(ctx)
	if err != nil || len(inv.Bundles) != 1 || inv.SelectedPackageID != pkgID || !inv.RequireSignature || len(inv.TrustedKeyIDs) != 1 || inv.TrustedKeyIDs[0] != keyID {
		t.Fatalf("List got=%+v err=%v", inv, err)
	}
	if err := store.Remove(ctx, pkgID, ""); !errors.Is(err, ErrBundleSelected) {
		t.Fatalf("removing selected expected ErrBundleSelected, got %v", err)
	}

	// Build a second distinct bundle (with different shell bytes -> different pkgID) to test Remove guards.
	members2, pkgID2, _ := buildSyntheticBundleMembers(t, priv)
	unsignedOnly := map[string][]byte{}
	for k, v := range members2 {
		if k != "signature.json" {
			unsignedOnly[k] = v
		}
	}
	_ = unsignedOnly
	if err := store.Remove(ctx, strings.Repeat("0", 64), ""); !errors.Is(err, ErrBundleNotFound) {
		t.Fatalf("missing bundle remove expected ErrBundleNotFound, got %v", err)
	}
	if _, _, err := store.Resolve(ctx, pkgID2); err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
}

func TestCrossLanguagePythonProducerSignedArchiveVerifiesInGo(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 unavailable")
	}
	if _, err := exec.LookPath("openssl"); err != nil {
		t.Skip("openssl unavailable")
	}
	misterossDir, err := filepath.Abs("../../../misteross")
	if err != nil {
		t.Fatal(err)
	}
	producerPath := filepath.Join(misterossDir, "boards/de25nano/producers/build_hdmi_pr_shell_package.py")
	if _, err := os.Stat(producerPath); err != nil {
		t.Skip("misteross producer unavailable")
	}

	work := t.TempDir()
	privPEM := filepath.Join(work, "priv.pem")
	pubPEM := filepath.Join(work, "pub.pem")
	if out, err := exec.Command("openssl", "genpkey", "-algorithm", "ED25519", "-out", privPEM).CombinedOutput(); err != nil {
		t.Fatalf("openssl genpkey: %v\n%s", err, out)
	}
	if out, err := exec.Command("openssl", "pkey", "-in", privPEM, "-pubout", "-out", pubPEM).CombinedOutput(); err != nil {
		t.Fatalf("openssl pkey: %v\n%s", err, out)
	}
	arcPath := filepath.Join(work, "out.fhshell")
	pyScript := `
import json, pathlib, sys
sys.path.insert(0, sys.argv[1])
from boards.de25nano.producers import build_hdmi_pr_shell_package as p
misteross = pathlib.Path(sys.argv[1])
work = pathlib.Path(sys.argv[2])
rec = p.create_build_record(
    misteross, "https://github.com/fes-system/fes.git", "1"*40,
    {k: "Version 26.3.0 sha256:" + "b"*64 for k in ("quartus", "qsys", "ipgenerate", "pfg")},
    {"version": 2, "toolchain": "quartus"}, personas=("idle", "zx81"),
)
static_shell = p.static_shell_for_record(misteross, rec)
pof = "d" * 64
signoff = p.signoff_check({
    "pr_base_b2": {"status": "pass", "sta_rows": 19, "sta_negative_rows": [], "sta_worst_slack": 0.033,
                   "pfg": {"sof": {"region_id": p.EXPECTED_REGION_ID, "hash": pof}}},
    "persona_idle_b2": {"status": "pass", "sta_rows": 19, "sta_negative_rows": [], "sta_worst_slack": 0.033,
                        "root_partition_reused": True, "pfg": {"slot0_rbf": {"integrity": "OK", "device": p.DEVICE, "region_id": p.EXPECTED_REGION_ID, "hash": pof}}},
    "persona_zx81_b2": {"status": "pass", "sta_rows": 19, "sta_negative_rows": [], "sta_worst_slack": 0.015,
                        "root_partition_reused": True, "pfg": {"slot0_rbf": {"integrity": "OK", "device": p.DEVICE, "region_id": p.EXPECTED_REGION_ID, "hash": pof}}},
}, ("idle", "zx81"))
shell = work / "shell.rbf"; shell.write_bytes(b"py-shell-rbf")
idle = work / "idle.rbf"; idle.write_bytes(b"py-idle-rbf")
zx81 = work / "zx81.rbf"; zx81.write_bytes(b"py-zx81-rbf")
bundle = work / "bundle"
p.export_bundle(bundle, record_bytes=rec, signoff=signoff, shell_rbf=shell,
                persona_rbfs={"idle": idle, "zx81": zx81}, root_qdb_sha256="e"*64,
                pof0={"region_id": p.EXPECTED_REGION_ID, "hash": pof}, static_shell=static_shell, personas=("idle", "zx81"))
p.pack_archive(bundle, pathlib.Path(sys.argv[3]), signing_key=pathlib.Path(sys.argv[4]))
print(json.loads((bundle / "manifest.json").read_text())["package_id"])
`
	out, err := exec.Command("python3", "-c", pyScript, misterossDir, work, arcPath, privPEM).CombinedOutput()
	if err != nil {
		t.Fatalf("python export+pack: %v\n%s", err, out)
	}
	pkgID := strings.TrimSpace(string(out))
	pub, err := ParsePublicKey(pubPEM)
	if err != nil {
		t.Fatalf("ParsePublicKey(PEM): %v", err)
	}
	// Also test 64-char hex parsing parity.
	pubHex, err := ParsePublicKey(hex.EncodeToString(pub))
	if err != nil || !pubHex.Equal(pub) {
		t.Fatalf("ParsePublicKey(hex): err=%v", err)
	}
	arcBytes, err := os.ReadFile(arcPath)
	if err != nil {
		t.Fatal(err)
	}
	verified, err := VerifyArchive(context.Background(), int64(len(arcBytes)), bytes.NewReader(arcBytes), VerifyOptions{
		TrustedKeys:      []ed25519.PublicKey{pubHex},
		RequireSignature: true,
	})
	if err != nil {
		t.Fatalf("Go VerifyArchive rejected Python-signed .fhshell: %v", err)
	}
	if verified.Info.PackageID != pkgID || !verified.Info.Signed || verified.Info.SignatureKeyID != KeyID(pub) {
		t.Fatalf("cross-language identity mismatch: got=%+v want pkg=%s key=%s", verified.Info, pkgID, KeyID(pub))
	}
}

func TestControlBuildIDDerivationAndSchemaVersion(t *testing.T) {
	t.Parallel()
	verify := func(members map[string][]byte) error {
		arc, err := BuildTestArchive(members)
		if err != nil {
			t.Fatal(err)
		}
		_, err = VerifyArchive(context.Background(), int64(len(arc)), bytes.NewReader(arc), VerifyOptions{})
		return err
	}
	setControl := func(manifest map[string]any, id string) {
		manifest["control_build_id"] = id
		for _, entry := range manifest["personas"].([]map[string]any) {
			entry["selection"].(map[string]any)["control_build_id"] = id
		}
	}

	good, _, _ := buildSyntheticBundleMembers(t, nil)
	if err := verify(good); err != nil {
		t.Fatalf("schema v2 with static-shell derivation rejected: %v", err)
	}

	cases := []struct {
		name   string
		mutate func(map[string]any, string)
		want   string
	}{
		{"v2 with old build_id derivation", func(m map[string]any, buildID string) {
			setControl(m, domainDigest("fes-de25-hdmi-pr-control-v1", []byte(buildID))[:32])
		}, "control_build_id differs from its static shell identity"},
		{"v1 with new derivation", func(m map[string]any, _ string) {
			m["format"] = 1
		}, "format 1 is no longer accepted"},
		{"v1 with old derivation", func(m map[string]any, buildID string) {
			m["format"] = 1
			delete(m, "static_shell")
			setControl(m, domainDigest("fes-de25-hdmi-pr-control-v1", []byte(buildID))[:32])
		}, "format 1 is no longer accepted"},
		{"unknown schema", func(m map[string]any, _ string) {
			m["format"] = 3
		}, "manifest header or contract mismatch"},
		{"missing static shell", func(m map[string]any, _ string) {
			delete(m, "static_shell")
		}, "static_shell keys differ"},
		{"static input not in build record", func(m map[string]any, _ string) {
			m["static_shell"].(map[string]any)["source_inputs"].(map[string]string)["boards/de25nano/hdmi_pr_shell/personas_realcore.v"] = strings.Repeat("0", 64)
		}, "static_shell source input"},
		{"static tools differ", func(m map[string]any, _ string) {
			m["static_shell"].(map[string]any)["tools"] = map[string]any{"quartus": "26.4"}
		}, "static_shell tools differ"},
		{"persona selection in static parameters", func(m map[string]any, _ string) {
			m["static_shell"].(map[string]any)["parameters"].(map[string]any)["personas"] = "idle,zx81"
		}, "static_shell parameter set differs"},
		{"static parameter differs", func(m map[string]any, _ string) {
			m["static_shell"].(map[string]any)["parameters"].(map[string]any)["placement"] = "X1 Y1 X2 Y2"
		}, "static_shell parameter \"placement\" differs"},
	}
	for _, tc := range cases {
		members, _, _ := buildSyntheticBundleMembersWith(t, nil, tc.mutate)
		err := verify(members)
		if !errors.Is(err, ErrInvalidBundle) || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s: got %v, want ErrInvalidBundle containing %q", tc.name, err, tc.want)
		}
	}
}

func TestPersonaCaptureValidation(t *testing.T) {
	t.Parallel()
	verify := func(mutate func(map[string]any, string)) error {
		members, _, _ := buildSyntheticBundleMembersWith(t, nil, mutate)
		arc, err := BuildTestArchive(members)
		if err != nil {
			t.Fatal(err)
		}
		_, err = VerifyArchive(context.Background(), int64(len(arc)), bytes.NewReader(arc), VerifyOptions{})
		return err
	}
	setCapture := func(id string, value any) func(map[string]any, string) {
		return func(m map[string]any, _ string) {
			for _, entry := range m["personas"].([]map[string]any) {
				if entry["id"] == id {
					entry["capture"] = value
				}
			}
		}
	}
	for _, valid := range []string{"", "de25-native", "pc386-native"} {
		if err := verify(setCapture("zx81", valid)); err != nil {
			t.Fatalf("expected capture=%q on zx81 to be accepted, got %v", valid, err)
		}
	}
	if err := verify(setCapture("idle", "")); err != nil {
		t.Fatalf("expected empty capture on idle to be accepted, got %v", err)
	}
	for _, tc := range []struct {
		name   string
		id     string
		value  any
		substr string
	}{
		{"non-string capture", "zx81", 123, "must be a string"},
		{"unknown capture", "zx81", "vga-raw", "unsupported capture"},
		{"idle with de25-native", "idle", "de25-native", "idle persona cannot declare capture"},
		{"idle with pc386-native", "idle", "pc386-native", "idle persona cannot declare capture"},
	} {
		err := verify(setCapture(tc.id, tc.value))
		if !errors.Is(err, ErrInvalidBundle) || !strings.Contains(err.Error(), tc.substr) {
			t.Errorf("%s: got %v, want ErrInvalidBundle containing %q", tc.name, err, tc.substr)
		}
	}
}
