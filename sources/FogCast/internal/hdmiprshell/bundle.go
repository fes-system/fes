// Package hdmiprshell verifies sealed DE25 persistent HDMI+PR shell archives
// (.fhshell) and manages trusted Ed25519-verified target bundle storage.
package hdmiprshell

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	MaxArchiveSize     int64 = 64 << 20
	MaxBundleFileBytes int64 = 33554432
	MaxJSONBytes       int64 = 1 << 20
	MaxKeyBytes        int64 = 16 << 10

	bundleKind             = "de25-hdmi-pr-shell-bundle"
	contractName           = "de25-hdmi-pr-shell-v1"
	deviceName             = "A5EB013BB23BE4SCS"
	programmingProfileName = "de25-linux-computer-v1"
	expectedRegionID       = "0x01000000"
	idlePersonaID          = uint32(0xc0030001)
	expectedInterfaceSHA   = "72198f9f9e2b86c4d4c53b582275c1a29f9457d3f63d8f593611642493045209"
	expectedClockResetSHA  = "b3c7fb4298eef9ea81ed983633dd4eb527fb55423d73d0d605f24129c774ccc6"
	signatureDomain        = "FES-HDMI-PR-SHELL-V1\n"

	// bundleFormat is the manifest.json schema version. Format 2 derives
	// control_build_id from the manifest static_shell identity, not build_id.
	bundleFormat      = 2
	staticShellFormat = 1
	staticShellKind   = "de25-hdmi-pr-static-shell"
	controlDomain     = "fes-de25-hdmi-pr-static-control-v1"
)

// staticShellParameters are the build-record parameters the producer binds
// into the static shell identity; persona selection is never one of them.
var staticShellParameters = []string{
	"clock_reset_sha256",
	"contract",
	"device",
	"hps_initialization",
	"interface_sha256",
	"pixel_clock_hz",
	"placement",
	"programming_profile",
	"routing",
	"source_closure_policy",
	"system_clock_hz",
}

var (
	ErrInvalidBundle     = errors.New("hdmi-pr-shell: invalid bundle")
	ErrBundleNotFound    = errors.New("hdmi-pr-shell: bundle not found")
	ErrBundleSelected    = errors.New("hdmi-pr-shell: cannot remove selected bundle")
	ErrBundleInUse       = errors.New("hdmi-pr-shell: cannot remove active bundle")
	ErrNoSelection       = errors.New("hdmi-pr-shell: no bundle is selected")
	ErrSignatureRequired = errors.New("hdmi-pr-shell: signature required")
	ErrInvalidSignature  = errors.New("hdmi-pr-shell: signature verification failed")
)

var nonDesignV1Inputs = map[string]struct{}{
	"scripts/input_identity.py":                      {},
	"scripts/export_core_package.py":                 {},
	"scripts/core_package.py":                        {},
	"scripts/rfc3986_validator.py":                   {},
	"scripts/source_repository.py":                   {},
	"scripts/source_provenance.py":                   {},
	"scripts/source_closure.py":                      {},
	"scripts/source_closures.json":                   {},
	"cores/fes-pc386/tools/pc386_seal_evidence.py":   {},
	"boards/de25nano/package/export_core_package.py": {},
	"boards/de25nano/package/core_package.py":        {},
	"boards/de25nano/scanout/async_inputs.py":        {},
	"scripts/bootstrap.sh":                           {},
	"scripts/lockfile.py":                            {},
	"scripts/toolchain_cache.py":                     {},
	"scripts/functional_execution.py":                {},
	"scripts/compiler_read_audit.py":                 {},
	"scripts/quartus_tools.py":                       {},
	"cores/fes-pc386/tools/pc386_execution.py":       {},
	"cores/fes-pc386/tools/pc386_owned_job.py":       {},
}

var excludedDesignKeys = map[string]struct{}{
	"repository":    {},
	"revision":      {},
	"source_path":   {},
	"source_roots":  {},
	"tools":         {},
	"toolchain":     {},
	"source_inputs": {},
	"parameters":    {},
	"identities":    {},
}

var toolchainParams = map[string]struct{}{
	"execution_sha256":         {},
	"gpu_device":               {},
	"gpu_backend":              {},
	"gpu_architectures":        {},
	"toolchain_configuration":  {},
	"toolchain_lock":           {},
	"toolchain_lock_sha256":    {},
	"compiler":                 {},
	"pnr_recipe_sha256":        {},
	"quartus_version":          {},
	"quartus_threads":          {},
	"selection_only":           {},
	"toolchain_pins":           {},
	"front_end":                {},
	"front_end_program_sha256": {},
	"quartus_qsf_sha256":       {},
}

type VerifyOptions struct {
	TrustedKeys      []ed25519.PublicKey
	RequireSignature bool
}

type VerifiedBundle struct {
	Info    protocol.HdmiPrShellBundleInfo
	Members map[string][]byte
}

// ParsePublicKey parses either a 64-char hex Ed25519 public key string or a
// path to a 64-char hex / SPKI PEM file.
func ParsePublicKey(spec string) (ed25519.PublicKey, error) {
	trimmed := strings.TrimSpace(spec)
	if trimmed == "" {
		return nil, errors.New("hdmi-pr-shell: empty Ed25519 public key")
	}
	if len(trimmed) == ed25519.PublicKeySize*2 && isHex(trimmed) {
		raw, err := hex.DecodeString(strings.ToLower(trimmed))
		if err == nil && len(raw) == ed25519.PublicKeySize {
			return ed25519.PublicKey(raw), nil
		}
	}
	info, err := os.Lstat(trimmed)
	if err != nil {
		return nil, fmt.Errorf("hdmi-pr-shell: open public key %q: %w", trimmed, err)
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > MaxKeyBytes {
		return nil, fmt.Errorf("hdmi-pr-shell: invalid public key file %q", trimmed)
	}
	raw, err := os.ReadFile(trimmed)
	if err != nil {
		return nil, err
	}
	if text := strings.TrimSpace(string(raw)); len(text) == ed25519.PublicKeySize*2 && isHex(text) {
		decoded, err := hex.DecodeString(strings.ToLower(text))
		if err == nil && len(decoded) == ed25519.PublicKeySize {
			return ed25519.PublicKey(decoded), nil
		}
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, errors.New("hdmi-pr-shell: public key is neither 64-hex nor PEM")
	}
	parsed, err := x509.ParsePKIXPublicKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("hdmi-pr-shell: parse PEM public key: %w", err)
	}
	edPub, ok := parsed.(ed25519.PublicKey)
	if !ok || len(edPub) != ed25519.PublicKeySize {
		return nil, errors.New("hdmi-pr-shell: PEM public key is not Ed25519")
	}
	return edPub, nil
}

// KeyID returns the 16-char lowercase hex identifier for an Ed25519 public key.
func KeyID(pub ed25519.PublicKey) string {
	sum := sha256.Sum256(pub)
	return hex.EncodeToString(sum[:])[:16]
}

// SigningPayload constructs the domain-separated UTF-8 message signed in signature.json.
func SigningPayload(packageID, buildInputsSHA, timingSignoffSHA string) []byte {
	return []byte(fmt.Sprintf("%spackage_id=%s\nbuild_inputs_sha256=%s\ntiming_signoff_sha256=%s\n",
		signatureDomain, packageID, buildInputsSHA, timingSignoffSHA))
}

func isLowerHex(s string, length int) bool {
	if len(s) != length {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func isNonZeroLowerHex32(s string) bool {
	return isLowerHex(s, 32) && s != strings.Repeat("0", 32)
}

func validSafeFilename(name string) bool {
	if name == "" || name == "." || name == ".." {
		return false
	}
	return !strings.ContainsAny(name, "/\\\x00")
}

func sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func domainDigest(domain string, payload []byte) string {
	h := sha256.New()
	_, _ = h.Write([]byte(domain))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write(payload)
	return hex.EncodeToString(h.Sum(nil))
}

// --- Strict RFC 8259 JSON parser (duplicate-key rejecting, int-preserving) ---

type jsonKind int

const (
	kindNull jsonKind = iota
	kindBool
	kindInt
	kindUint
	kindFloat
	kindString
	kindArray
	kindObject
)

type jsonEntry struct {
	key string
	val jsonVal
}

type jsonVal struct {
	kind jsonKind
	b    bool
	i    int64
	u    uint64
	f    float64
	s    string
	arr  []jsonVal
	obj  []jsonEntry
}

func (v jsonVal) field(key string) (jsonVal, bool) {
	if v.kind != kindObject {
		return jsonVal{}, false
	}
	for _, entry := range v.obj {
		if entry.key == key {
			return entry.val, true
		}
	}
	return jsonVal{}, false
}

func (v jsonVal) getString(key string) (string, bool) {
	f, ok := v.field(key)
	if !ok || f.kind != kindString {
		return "", false
	}
	return f.s, true
}

func (v jsonVal) getBool(key string) (bool, bool) {
	f, ok := v.field(key)
	if !ok || f.kind != kindBool {
		return false, false
	}
	return f.b, true
}

func (v jsonVal) getUint64(key string) (uint64, bool) {
	f, ok := v.field(key)
	if !ok {
		return 0, false
	}
	if f.kind == kindUint {
		return f.u, true
	}
	if f.kind == kindInt && f.i >= 0 {
		return uint64(f.i), true
	}
	return 0, false
}

func (v jsonVal) getFloat(key string) (float64, bool) {
	f, ok := v.field(key)
	if !ok {
		return 0, false
	}
	switch f.kind {
	case kindFloat:
		return f.f, true
	case kindInt:
		return float64(f.i), true
	case kindUint:
		return float64(f.u), true
	default:
		return 0, false
	}
}

type strictParser struct {
	raw []byte
	pos int
}

func parseStrictJSONObject(raw []byte) (jsonVal, error) {
	if int64(len(raw)) > MaxJSONBytes {
		return jsonVal{}, fmt.Errorf("%w: metadata exceeds 1 MiB", ErrInvalidBundle)
	}
	if !utf8.Valid(raw) {
		return jsonVal{}, fmt.Errorf("%w: metadata is not valid UTF-8", ErrInvalidBundle)
	}
	p := &strictParser{raw: raw}
	p.skipWS()
	val, err := p.parseValue(0)
	if err != nil {
		return jsonVal{}, err
	}
	p.skipWS()
	if p.pos != len(p.raw) || val.kind != kindObject {
		return jsonVal{}, fmt.Errorf("%w: expected single JSON object", ErrInvalidBundle)
	}
	return val, nil
}

func (p *strictParser) skipWS() {
	for p.pos < len(p.raw) {
		switch p.raw[p.pos] {
		case ' ', '\n', '\r', '\t':
			p.pos++
		default:
			return
		}
	}
}

func (p *strictParser) parseValue(depth int) (jsonVal, error) {
	if depth > 16 {
		return jsonVal{}, fmt.Errorf("%w: JSON nesting exceeds 16", ErrInvalidBundle)
	}
	if p.pos >= len(p.raw) {
		return jsonVal{}, fmt.Errorf("%w: unexpected EOF in JSON", ErrInvalidBundle)
	}
	switch p.raw[p.pos] {
	case '{':
		return p.parseObject(depth + 1)
	case '[':
		return p.parseArray(depth + 1)
	case '"':
		s, err := p.parseString()
		return jsonVal{kind: kindString, s: s}, err
	case 't':
		if bytes.HasPrefix(p.raw[p.pos:], []byte("true")) {
			p.pos += 4
			return jsonVal{kind: kindBool, b: true}, nil
		}
	case 'f':
		if bytes.HasPrefix(p.raw[p.pos:], []byte("false")) {
			p.pos += 5
			return jsonVal{kind: kindBool, b: false}, nil
		}
	case 'n':
		if bytes.HasPrefix(p.raw[p.pos:], []byte("null")) {
			p.pos += 4
			return jsonVal{kind: kindNull}, nil
		}
	default:
		if p.raw[p.pos] == '-' || (p.raw[p.pos] >= '0' && p.raw[p.pos] <= '9') {
			return p.parseNumber()
		}
	}
	return jsonVal{}, fmt.Errorf("%w: invalid JSON token", ErrInvalidBundle)
}

func (p *strictParser) parseObject(depth int) (jsonVal, error) {
	p.pos++
	p.skipWS()
	entries := []jsonEntry{}
	if p.pos < len(p.raw) && p.raw[p.pos] == '}' {
		p.pos++
		return jsonVal{kind: kindObject, obj: entries}, nil
	}
	seen := map[string]struct{}{}
	for {
		p.skipWS()
		if p.pos >= len(p.raw) || p.raw[p.pos] != '"' {
			return jsonVal{}, fmt.Errorf("%w: expected JSON object key", ErrInvalidBundle)
		}
		key, err := p.parseString()
		if err != nil {
			return jsonVal{}, err
		}
		if _, dup := seen[key]; dup {
			return jsonVal{}, fmt.Errorf("%w: duplicate JSON key %q", ErrInvalidBundle, key)
		}
		seen[key] = struct{}{}
		p.skipWS()
		if p.pos >= len(p.raw) || p.raw[p.pos] != ':' {
			return jsonVal{}, fmt.Errorf("%w: missing JSON colon", ErrInvalidBundle)
		}
		p.pos++
		p.skipWS()
		val, err := p.parseValue(depth)
		if err != nil {
			return jsonVal{}, err
		}
		entries = append(entries, jsonEntry{key: key, val: val})
		p.skipWS()
		if p.pos >= len(p.raw) {
			return jsonVal{}, fmt.Errorf("%w: unterminated JSON object", ErrInvalidBundle)
		}
		if p.raw[p.pos] == '}' {
			p.pos++
			return jsonVal{kind: kindObject, obj: entries}, nil
		}
		if p.raw[p.pos] != ',' {
			return jsonVal{}, fmt.Errorf("%w: missing JSON comma", ErrInvalidBundle)
		}
		p.pos++
	}
}

func (p *strictParser) parseArray(depth int) (jsonVal, error) {
	p.pos++
	p.skipWS()
	items := []jsonVal{}
	if p.pos < len(p.raw) && p.raw[p.pos] == ']' {
		p.pos++
		return jsonVal{kind: kindArray, arr: items}, nil
	}
	for {
		p.skipWS()
		item, err := p.parseValue(depth)
		if err != nil {
			return jsonVal{}, err
		}
		items = append(items, item)
		p.skipWS()
		if p.pos >= len(p.raw) {
			return jsonVal{}, fmt.Errorf("%w: unterminated JSON array", ErrInvalidBundle)
		}
		if p.raw[p.pos] == ']' {
			p.pos++
			return jsonVal{kind: kindArray, arr: items}, nil
		}
		if p.raw[p.pos] != ',' {
			return jsonVal{}, fmt.Errorf("%w: missing JSON array comma", ErrInvalidBundle)
		}
		p.pos++
	}
}

func (p *strictParser) parseString() (string, error) {
	start := p.pos
	if p.raw[p.pos] != '"' {
		return "", fmt.Errorf("%w: expected string quote", ErrInvalidBundle)
	}
	p.pos++
	for p.pos < len(p.raw) {
		b := p.raw[p.pos]
		if b == '"' {
			p.pos++
			var decoded string
			if err := json.Unmarshal(p.raw[start:p.pos], &decoded); err != nil {
				return "", fmt.Errorf("%w: invalid JSON string: %v", ErrInvalidBundle, err)
			}
			return decoded, nil
		}
		if b < 0x20 {
			return "", fmt.Errorf("%w: unescaped control character in JSON string", ErrInvalidBundle)
		}
		if b == '\\' {
			p.pos += 2
			continue
		}
		p.pos++
	}
	return "", fmt.Errorf("%w: unterminated JSON string", ErrInvalidBundle)
}

func (p *strictParser) parseNumber() (jsonVal, error) {
	start := p.pos
	if p.raw[p.pos] == '-' {
		p.pos++
	}
	if p.pos >= len(p.raw) {
		return jsonVal{}, fmt.Errorf("%w: invalid JSON number", ErrInvalidBundle)
	}
	if p.raw[p.pos] == '0' {
		p.pos++
	} else if p.raw[p.pos] >= '1' && p.raw[p.pos] <= '9' {
		for p.pos < len(p.raw) && p.raw[p.pos] >= '0' && p.raw[p.pos] <= '9' {
			p.pos++
		}
	} else {
		return jsonVal{}, fmt.Errorf("%w: invalid JSON number", ErrInvalidBundle)
	}
	isFloat := false
	if p.pos < len(p.raw) && p.raw[p.pos] == '.' {
		isFloat = true
		p.pos++
		if p.pos >= len(p.raw) || p.raw[p.pos] < '0' || p.raw[p.pos] > '9' {
			return jsonVal{}, fmt.Errorf("%w: invalid JSON fraction", ErrInvalidBundle)
		}
		for p.pos < len(p.raw) && p.raw[p.pos] >= '0' && p.raw[p.pos] <= '9' {
			p.pos++
		}
	}
	if p.pos < len(p.raw) && (p.raw[p.pos] == 'e' || p.raw[p.pos] == 'E') {
		isFloat = true
		p.pos++
		if p.pos < len(p.raw) && (p.raw[p.pos] == '+' || p.raw[p.pos] == '-') {
			p.pos++
		}
		if p.pos >= len(p.raw) || p.raw[p.pos] < '0' || p.raw[p.pos] > '9' {
			return jsonVal{}, fmt.Errorf("%w: invalid JSON exponent", ErrInvalidBundle)
		}
		for p.pos < len(p.raw) && p.raw[p.pos] >= '0' && p.raw[p.pos] <= '9' {
			p.pos++
		}
	}
	tok := string(p.raw[start:p.pos])
	if !isFloat {
		if tok[0] == '-' {
			if iv, err := strconv.ParseInt(tok, 10, 64); err == nil {
				return jsonVal{kind: kindInt, i: iv}, nil
			}
		} else {
			if uv, err := strconv.ParseUint(tok, 10, 64); err == nil {
				if uv <= math.MaxInt64 {
					return jsonVal{kind: kindInt, i: int64(uv)}, nil
				}
				return jsonVal{kind: kindUint, u: uv}, nil
			}
		}
	}
	fv, err := strconv.ParseFloat(tok, 64)
	if err != nil || math.IsNaN(fv) || math.IsInf(fv, 0) {
		return jsonVal{}, fmt.Errorf("%w: JSON number out of range", ErrInvalidBundle)
	}
	return jsonVal{kind: kindFloat, f: fv}, nil
}

func appendCanonicalString(buf *bytes.Buffer, s string, escapeNonASCII bool) {
	buf.WriteByte('"')
	for _, r := range s {
		switch r {
		case '"':
			buf.WriteString(`\"`)
		case '\\':
			buf.WriteString(`\\`)
		case '\b':
			buf.WriteString(`\b`)
		case '\f':
			buf.WriteString(`\f`)
		case '\n':
			buf.WriteString(`\n`)
		case '\r':
			buf.WriteString(`\r`)
		case '\t':
			buf.WriteString(`\t`)
		default:
			if r < 0x20 {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else if r < 0x80 || !escapeNonASCII {
				buf.WriteRune(r)
			} else if r <= 0xffff {
				fmt.Fprintf(buf, `\u%04x`, r)
			} else {
				cp := r - 0x10000
				hi := 0xd800 + (cp >> 10)
				lo := 0xdc00 + (cp & 0x3ff)
				fmt.Fprintf(buf, `\u%04x\u%04x`, hi, lo)
			}
		}
	}
	buf.WriteByte('"')
}

func appendCanonicalJSON(buf *bytes.Buffer, v jsonVal, escapeNonASCII bool) error {
	switch v.kind {
	case kindNull:
		buf.WriteString("null")
	case kindBool:
		if v.b {
			buf.WriteString("true")
		} else {
			buf.WriteString("false")
		}
	case kindInt:
		buf.WriteString(strconv.FormatInt(v.i, 10))
	case kindUint:
		buf.WriteString(strconv.FormatUint(v.u, 10))
	case kindFloat:
		return fmt.Errorf("%w: non-canonical float in identity JSON", ErrInvalidBundle)
	case kindString:
		appendCanonicalString(buf, v.s, escapeNonASCII)
	case kindArray:
		buf.WriteByte('[')
		for i, item := range v.arr {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := appendCanonicalJSON(buf, item, escapeNonASCII); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
	case kindObject:
		sorted := make([]jsonEntry, len(v.obj))
		copy(sorted, v.obj)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i].key < sorted[j].key })
		buf.WriteByte('{')
		for i, entry := range sorted {
			if i > 0 {
				buf.WriteByte(',')
			}
			appendCanonicalString(buf, entry.key, escapeNonASCII)
			buf.WriteByte(':')
			if err := appendCanonicalJSON(buf, entry.val, escapeNonASCII); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
	default:
		return fmt.Errorf("%w: unsupported JSON value", ErrInvalidBundle)
	}
	return nil
}

func canonicalJSON(v jsonVal, escapeNonASCII bool) ([]byte, error) {
	var buf bytes.Buffer
	if err := appendCanonicalJSON(&buf, v, escapeNonASCII); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func isLockBasename(path string) bool {
	base := path
	if idx := strings.LastIndexByte(path, '/'); idx >= 0 {
		base = path[idx+1:]
	}
	return base == "toolchain.lock" || base == "quartus.lock"
}

func isDesignV1Input(path string) bool {
	if isLockBasename(path) {
		return false
	}
	_, excluded := nonDesignV1Inputs[path]
	return !excluded
}

func parseCommaSet(csv string) (map[string]struct{}, error) {
	out := map[string]struct{}{}
	for _, raw := range strings.Split(csv, ",") {
		part := strings.TrimSpace(raw)
		if part == "" {
			continue
		}
		if _, dup := out[part]; dup {
			return nil, fmt.Errorf("%w: duplicate persona %q in build-inputs.json", ErrInvalidBundle, part)
		}
		out[part] = struct{}{}
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("%w: empty personas in build-inputs.json", ErrInvalidBundle)
	}
	return out, nil
}

func verifyBuildInputsRecord(raw []byte) (string, map[string]struct{}, jsonVal, error) {
	rec, err := parseStrictJSONObject(raw)
	if err != nil {
		return "", nil, jsonVal{}, err
	}
	buildID, personas, err := verifyBuildInputsFields(rec)
	return buildID, personas, rec, err
}

func verifyBuildInputsFields(rec jsonVal) (string, map[string]struct{}, error) {
	fmtVer, ok := rec.getUint64("format")
	if !ok || fmtVer != 2 {
		return "", nil, fmt.Errorf("%w: build-inputs.json must use format 2", ErrInvalidBundle)
	}
	sourceInputs, ok1 := rec.field("source_inputs")
	params, ok2 := rec.field("parameters")
	idents, ok3 := rec.field("identities")
	if !ok1 || sourceInputs.kind != kindObject || len(sourceInputs.obj) == 0 ||
		!ok2 || params.kind != kindObject ||
		!ok3 || idents.kind != kindObject {
		return "", nil, fmt.Errorf("%w: build-inputs.json missing source_inputs, parameters, or identities", ErrInvalidBundle)
	}
	policy, okP := params.getString("identity_policy")
	personasCSV, okPers := params.getString("personas")
	recDigest, okRec := idents.getString("record")
	desDigest, okDes := idents.getString("design")
	if !okP || policy != "design-v1" || !okPers || !okRec || !isLowerHex(recDigest, 64) || !okDes || !isLowerHex(desDigest, 64) {
		return "", nil, fmt.Errorf("%w: build-inputs.json identity_policy, personas, or identities invalid", ErrInvalidBundle)
	}
	recordPersonas, err := parseCommaSet(personasCSV)
	if err != nil {
		return "", nil, err
	}

	orig := jsonVal{kind: kindObject}
	for _, entry := range rec.obj {
		if entry.key != "identities" {
			orig.obj = append(orig.obj, entry)
		}
	}
	origCanon, err := canonicalJSON(orig, false)
	if err != nil {
		return "", nil, err
	}
	origCanon = append(origCanon, '\n')
	if sha256Hex(origCanon) != recDigest {
		return "", nil, fmt.Errorf("%w: build-inputs.json record digest mismatch", ErrInvalidBundle)
	}

	design := jsonVal{kind: kindObject}
	for _, entry := range rec.obj {
		if _, ex := excludedDesignKeys[entry.key]; !ex {
			design.obj = append(design.obj, entry)
		}
	}
	designInputs := jsonVal{kind: kindObject}
	for _, entry := range sourceInputs.obj {
		if isDesignV1Input(entry.key) {
			designInputs.obj = append(designInputs.obj, entry)
		}
	}
	designParams := jsonVal{kind: kindObject}
	for _, entry := range params.obj {
		if _, tp := toolchainParams[entry.key]; !tp {
			designParams.obj = append(designParams.obj, entry)
		}
	}
	design.obj = append(design.obj,
		jsonEntry{key: "source_inputs", val: designInputs},
		jsonEntry{key: "parameters", val: designParams},
	)
	desCanon, err := canonicalJSON(design, false)
	if err != nil {
		return "", nil, err
	}
	if domainDigest("fes-design-v1", desCanon) != desDigest {
		return "", nil, fmt.Errorf("%w: build-inputs.json design digest mismatch", ErrInvalidBundle)
	}
	return desDigest[:32], recordPersonas, nil
}

func sameCanonical(a, b jsonVal) bool {
	ca, errA := canonicalJSON(a, true)
	cb, errB := canonicalJSON(b, true)
	return errA == nil && errB == nil && bytes.Equal(ca, cb)
}

// staticShellControlBuildID checks that the manifest static_shell object is a
// faithful projection of build-inputs.json and returns the control_build_id
// derived from it.
func staticShellControlBuildID(static jsonVal, rec jsonVal) (string, error) {
	if static.kind != kindObject || len(static.obj) != 5 {
		return "", fmt.Errorf("%w: manifest static_shell keys differ from schema", ErrInvalidBundle)
	}
	format, okF := static.getUint64("format")
	kind, okK := static.getString("kind")
	inputs, okI := static.field("source_inputs")
	tools, okT := static.field("tools")
	params, okP := static.field("parameters")
	if !okF || !okK || !okI || !okT || !okP {
		return "", fmt.Errorf("%w: manifest static_shell keys differ from schema", ErrInvalidBundle)
	}
	if format != staticShellFormat || kind != staticShellKind {
		return "", fmt.Errorf("%w: manifest static_shell format or kind differs", ErrInvalidBundle)
	}
	recInputs, _ := rec.field("source_inputs")
	if inputs.kind != kindObject || len(inputs.obj) == 0 {
		return "", fmt.Errorf("%w: manifest static_shell has no source inputs", ErrInvalidBundle)
	}
	for _, entry := range inputs.obj {
		want, ok := recInputs.getString(entry.key)
		if entry.val.kind != kindString || !isLowerHex(entry.val.s, 64) || !ok || want != entry.val.s {
			return "", fmt.Errorf("%w: manifest static_shell source input %q differs from build-inputs.json", ErrInvalidBundle, entry.key)
		}
	}
	recTools, okRT := rec.field("tools")
	if tools.kind != kindObject || !okRT || !sameCanonical(tools, recTools) {
		return "", fmt.Errorf("%w: manifest static_shell tools differ from build-inputs.json", ErrInvalidBundle)
	}
	recParams, _ := rec.field("parameters")
	if params.kind != kindObject || len(params.obj) != len(staticShellParameters) {
		return "", fmt.Errorf("%w: manifest static_shell parameter set differs from schema", ErrInvalidBundle)
	}
	for _, name := range staticShellParameters {
		got, ok := params.field(name)
		if !ok {
			return "", fmt.Errorf("%w: manifest static_shell parameter set differs from schema", ErrInvalidBundle)
		}
		want, okW := recParams.field(name)
		if !okW || !sameCanonical(got, want) {
			return "", fmt.Errorf("%w: manifest static_shell parameter %q differs from build-inputs.json", ErrInvalidBundle, name)
		}
	}
	canon, err := canonicalJSON(static, true)
	if err != nil {
		return "", err
	}
	return domainDigest(controlDomain, canon)[:32], nil
}

// ControlBuildIDForStaticShell derives control_build_id from a static_shell
// JSON object. Producers and test fixtures use it; verification also binds
// the object to build-inputs.json.
func ControlBuildIDForStaticShell(staticShellJSON []byte) (string, error) {
	static, err := parseStrictJSONObject(staticShellJSON)
	if err != nil {
		return "", err
	}
	canon, err := canonicalJSON(static, true)
	if err != nil {
		return "", err
	}
	return domainDigest(controlDomain, canon)[:32], nil
}

func checkPof0(obj jsonVal, regionID, hash string) error {
	pof0, ok := obj.field("pof0")
	if !ok || pof0.kind != kindObject {
		return fmt.Errorf("%w: missing pof0 object", ErrInvalidBundle)
	}
	r, ok1 := pof0.getString("region_id")
	h, ok2 := pof0.getString("hash")
	if !ok1 || !ok2 || r != regionID || h != hash {
		return fmt.Errorf("%w: POF0 mismatch", ErrInvalidBundle)
	}
	return nil
}

// VerifyArchive validates a canonical uncompressed ustar .fhshell archive from reader.
func VerifyArchive(ctx context.Context, length int64, reader io.Reader, opts VerifyOptions) (VerifiedBundle, error) {
	if ctx == nil || reader == nil {
		return VerifiedBundle{}, fmt.Errorf("%w: missing archive input", ErrInvalidBundle)
	}
	if length < 1 || length > MaxArchiveSize {
		return VerifiedBundle{}, fmt.Errorf("%w: archive length out of bounds", ErrInvalidBundle)
	}
	if err := ctx.Err(); err != nil {
		return VerifiedBundle{}, err
	}
	buf := make([]byte, int(length)+1)
	offset := 0
	stalled := 0
	for offset < len(buf) {
		if err := ctx.Err(); err != nil {
			return VerifiedBundle{}, err
		}
		chunk := buf[offset:min(offset+(64<<10), len(buf))]
		n, err := reader.Read(chunk)
		if n < 0 || n > len(chunk) {
			return VerifiedBundle{}, fmt.Errorf("%w: invalid reader count", ErrInvalidBundle)
		}
		offset += n
		if err != nil && !errors.Is(err, io.EOF) {
			return VerifiedBundle{}, err
		}
		if n == 0 {
			stalled++
			if stalled >= 100 {
				return VerifiedBundle{}, io.ErrNoProgress
			}
		} else {
			stalled = 0
		}
		if errors.Is(err, io.EOF) {
			break
		}
	}
	if int64(offset) != length {
		return VerifiedBundle{}, fmt.Errorf("%w: uploaded length differs from declared length", ErrInvalidBundle)
	}
	tr := tar.NewReader(bytes.NewReader(buf[:offset]))
	members := map[string][]byte{}
	var unpacked int64
	for {
		if err := ctx.Err(); err != nil {
			return VerifiedBundle{}, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return VerifiedBundle{}, fmt.Errorf("%w: invalid tar archive: %v", ErrInvalidBundle, err)
		}
		if !validSafeFilename(hdr.Name) {
			return VerifiedBundle{}, fmt.Errorf("%w: invalid tar member name %q", ErrInvalidBundle, hdr.Name)
		}
		if _, dup := members[hdr.Name]; dup {
			return VerifiedBundle{}, fmt.Errorf("%w: duplicate tar member %q", ErrInvalidBundle, hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			return VerifiedBundle{}, fmt.Errorf("%w: tar member %q is not a regular file", ErrInvalidBundle, hdr.Name)
		}
		if hdr.Mode&0o777 != 0o444 {
			return VerifiedBundle{}, fmt.Errorf("%w: tar member %q lacks 0444 permissions", ErrInvalidBundle, hdr.Name)
		}
		if hdr.Size <= 0 || hdr.Size > MaxBundleFileBytes {
			return VerifiedBundle{}, fmt.Errorf("%w: tar member %q size out of bounds", ErrInvalidBundle, hdr.Name)
		}
		unpacked += hdr.Size
		if unpacked > MaxArchiveSize {
			return VerifiedBundle{}, fmt.Errorf("%w: unpacked archive exceeds 64 MiB", ErrInvalidBundle)
		}
		data := make([]byte, hdr.Size)
		if _, err := io.ReadFull(tr, data); err != nil {
			return VerifiedBundle{}, fmt.Errorf("%w: failed reading tar member %q: %v", ErrInvalidBundle, hdr.Name, err)
		}
		extra := [1]byte{}
		if n, _ := tr.Read(extra[:]); n != 0 {
			return VerifiedBundle{}, fmt.Errorf("%w: tar member %q exceeded declared size", ErrInvalidBundle, hdr.Name)
		}
		members[hdr.Name] = data
	}
	if len(members) == 0 {
		return VerifiedBundle{}, fmt.Errorf("%w: empty .fhshell archive", ErrInvalidBundle)
	}
	return verifyMembers(members, opts, "")
}

// VerifyDirectory opens a sealed bundle directory without following symlinks,
// enforces read-only regular files, and runs full identity/STA/signature checks.
func VerifyDirectory(dir string, opts VerifyOptions, sourceLabel string) (VerifiedBundle, error) {
	info, err := os.Lstat(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return VerifiedBundle{}, ErrBundleNotFound
		}
		return VerifiedBundle{}, err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return VerifiedBundle{}, fmt.Errorf("%w: bundle path is not a regular directory", ErrInvalidBundle)
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return VerifiedBundle{}, err
	}
	defer root.Close()
	entries, err := os.ReadDir(dir)
	if err != nil {
		return VerifiedBundle{}, err
	}
	members := make(map[string][]byte, len(entries))
	var total int64
	for _, entry := range entries {
		name := entry.Name()
		if !validSafeFilename(name) {
			return VerifiedBundle{}, fmt.Errorf("%w: invalid entry %q", ErrInvalidBundle, name)
		}
		st, err := root.Lstat(name)
		if err != nil {
			return VerifiedBundle{}, err
		}
		if st.Mode()&os.ModeSymlink != 0 || !st.Mode().IsRegular() {
			return VerifiedBundle{}, fmt.Errorf("%w: entry %q is not a regular file", ErrInvalidBundle, name)
		}
		if st.Mode().Perm()&0o222 != 0 {
			return VerifiedBundle{}, fmt.Errorf("%w: entry %q is writable", ErrInvalidBundle, name)
		}
		if st.Size() <= 0 || st.Size() > MaxBundleFileBytes {
			return VerifiedBundle{}, fmt.Errorf("%w: entry %q size out of bounds", ErrInvalidBundle, name)
		}
		total += st.Size()
		if total > MaxArchiveSize {
			return VerifiedBundle{}, fmt.Errorf("%w: bundle exceeds 64 MiB bound", ErrInvalidBundle)
		}
		f, err := root.Open(name)
		if err != nil {
			return VerifiedBundle{}, err
		}
		data, err := io.ReadAll(io.LimitReader(f, st.Size()+1))
		_ = f.Close()
		if err != nil || int64(len(data)) != st.Size() {
			return VerifiedBundle{}, fmt.Errorf("%w: failed reading %q", ErrInvalidBundle, name)
		}
		members[name] = data
	}
	return verifyMembers(members, opts, sourceLabel)
}

func verifyMembers(members map[string][]byte, opts VerifyOptions, sourceLabel string) (VerifiedBundle, error) {
	biRaw, okBI := members["build-inputs.json"]
	manRaw, okMan := members["manifest.json"]
	tsRaw, okTS := members["timing-signoff.json"]
	if !okBI || !okMan || !okTS {
		return VerifiedBundle{}, fmt.Errorf("%w: bundle missing required JSON metadata", ErrInvalidBundle)
	}
	derivedBuildID, recordPersonas, record, err := verifyBuildInputsRecord(biRaw)
	if err != nil {
		return VerifiedBundle{}, err
	}
	man, err := parseStrictJSONObject(manRaw)
	if err != nil {
		return VerifiedBundle{}, err
	}
	fmtVer, okFmt := man.getUint64("format")
	kind, okKind := man.getString("kind")
	contract, okContract := man.getString("contract")
	dev, okDev := man.getString("device")
	prof, okProf := man.getString("programming_profile")
	if okFmt && fmtVer == 1 {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest format 1 is no longer accepted; format 2 derives control_build_id from the static shell identity", ErrInvalidBundle)
	}
	if !okFmt || fmtVer != bundleFormat || !okKind || kind != bundleKind ||
		!okContract || contract != contractName || !okDev || dev != deviceName ||
		!okProf || prof != programmingProfileName {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest header or contract mismatch", ErrInvalidBundle)
	}
	buildID, okBID := man.getString("build_id")
	ctrlID, okCID := man.getString("control_build_id")
	pkgID, okPID := man.getString("package_id")
	rootQDB, okQDB := man.getString("root_qdb_sha256")
	ifaceSHA, okIf := man.getString("interface_sha256")
	crSHA, okCR := man.getString("clock_reset_sha256")
	staticShell, okSS := man.field("static_shell")
	if !okSS {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest static_shell keys differ from schema", ErrInvalidBundle)
	}
	wantCtrlID, err := staticShellControlBuildID(staticShell, record)
	if err != nil {
		return VerifiedBundle{}, err
	}
	if okCID && isNonZeroLowerHex32(ctrlID) && ctrlID != wantCtrlID {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest control_build_id differs from its static shell identity", ErrInvalidBundle)
	}
	if !okBID || !isNonZeroLowerHex32(buildID) || buildID != derivedBuildID ||
		!okCID || ctrlID != wantCtrlID || !isNonZeroLowerHex32(ctrlID) ||
		!okPID || !isLowerHex(pkgID, 64) ||
		!okQDB || !isLowerHex(rootQDB, 64) ||
		!okIf || ifaceSHA != expectedInterfaceSHA ||
		!okCR || crSHA != expectedClockResetSHA {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest identities differ from contract", ErrInvalidBundle)
	}

	payload := jsonVal{kind: kindObject}
	for _, entry := range man.obj {
		if entry.key != "package_id" {
			payload.obj = append(payload.obj, entry)
		}
	}
	manCanon, err := canonicalJSON(payload, true)
	if err != nil {
		return VerifiedBundle{}, err
	}
	if domainDigest("fes-hdmi-pr-shell-bundle-v1", manCanon) != pkgID {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest package_id mismatch", ErrInvalidBundle)
	}

	pof0, okPof := man.field("pof0")
	if !okPof || pof0.kind != kindObject {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest pof0 missing", ErrInvalidBundle)
	}
	pofRegion, okPR := pof0.getString("region_id")
	pofHash, okPH := pof0.getString("hash")
	if !okPR || pofRegion != expectedRegionID || !okPH || !isLowerHex(pofHash, 64) {
		return VerifiedBundle{}, fmt.Errorf("%w: invalid manifest POF0", ErrInvalidBundle)
	}

	csr, okCSR := man.field("csr_offsets")
	if !okCSR || csr.kind != kindObject {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest csr_offsets missing", ErrInvalidBundle)
	}
	cPR, ok1 := csr.getString("fes_pr_control")
	cComp, ok2 := csr.getString("fes_pr_bridge_computer")
	cWin, ok3 := csr.getString("fes_pr_bridge_win_ctrl")
	if !ok1 || cPR != "0x10700" || !ok2 || cComp != "0x10300" || !ok3 || cWin != "0x10400" {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest csr_offsets mismatch", ErrInvalidBundle)
	}

	shellObj, okSh := man.field("shell")
	if !okSh || shellObj.kind != kindObject {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest shell descriptor missing", ErrInvalidBundle)
	}
	shellFile, okSF := shellObj.getString("file")
	shellSHA, okSS := shellObj.getString("sha256")
	shellSize, okSZ := shellObj.getUint64("size")
	if !okSF || shellFile != "shell.core.rbf" || !okSS || !isLowerHex(shellSHA, 64) || !okSZ || shellSize == 0 {
		return VerifiedBundle{}, fmt.Errorf("%w: invalid shell descriptor", ErrInvalidBundle)
	}
	shellBytes, hasShellBytes := members[shellFile]
	if !hasShellBytes || uint64(len(shellBytes)) != shellSize || sha256Hex(shellBytes) != shellSHA {
		return VerifiedBundle{}, fmt.Errorf("%w: shell.core.rbf digest or size mismatch", ErrInvalidBundle)
	}

	personasVal, okPV := man.field("personas")
	if !okPV || personasVal.kind != kindArray || len(personasVal.arr) == 0 {
		return VerifiedBundle{}, fmt.Errorf("%w: manifest declares no personas", ErrInvalidBundle)
	}
	expectedFiles := map[string]struct{}{
		"manifest.json":       {},
		"build-inputs.json":   {},
		"timing-signoff.json": {},
		"shell.core.rbf":      {},
	}
	personaNames := make([]string, 0, len(personasVal.arr))
	seenIDs := map[string]struct{}{}
	sawIdle := false
	for _, entry := range personasVal.arr {
		if entry.kind != kindObject {
			return VerifiedBundle{}, fmt.Errorf("%w: invalid persona entry", ErrInvalidBundle)
		}
		pid, okA := entry.getString("id")
		cid, okB := entry.getString("core_id")
		pfile, okC := entry.getString("file")
		psha, okD := entry.getString("sha256")
		psize, okE := entry.getUint64("size")
		hwid, okF := entry.getUint64("hardware_id")
		if !okA || pid == "" || !okB || cid == "" || !okC || !validSafeFilename(pfile) ||
			!okD || !isLowerHex(psha, 64) || !okE || psize == 0 || !okF || hwid == 0 || hwid > 0xffffffff {
			return VerifiedBundle{}, fmt.Errorf("%w: invalid persona metadata", ErrInvalidBundle)
		}
		if capVal, hasCap := entry.field("capture"); hasCap {
			if capVal.kind != kindString {
				return VerifiedBundle{}, fmt.Errorf("%w: persona %q capture field must be a string", ErrInvalidBundle, pid)
			}
			switch capVal.s {
			case "", "de25-native", "pc386-native":
			default:
				return VerifiedBundle{}, fmt.Errorf("%w: persona %q has unsupported capture %q", ErrInvalidBundle, pid, capVal.s)
			}
			if capVal.s != "" && (pid == "idle" || uint32(hwid) == idlePersonaID) {
				return VerifiedBundle{}, fmt.Errorf("%w: idle persona cannot declare capture", ErrInvalidBundle)
			}
		}
		if _, dup := seenIDs[pid]; dup {
			return VerifiedBundle{}, fmt.Errorf("%w: duplicate persona %q", ErrInvalidBundle, pid)
		}
		seenIDs[pid] = struct{}{}
		personaNames = append(personaNames, pid)
		if _, dupFile := expectedFiles[pfile]; dupFile {
			return VerifiedBundle{}, fmt.Errorf("%w: colliding persona file %q", ErrInvalidBundle, pfile)
		}
		expectedFiles[pfile] = struct{}{}
		if pid == "idle" {
			if uint32(hwid) != idlePersonaID {
				return VerifiedBundle{}, fmt.Errorf("%w: idle hardware_id mismatch", ErrInvalidBundle)
			}
			sawIdle = true
		}
		sel, okSel := entry.field("selection")
		if !okSel || sel.kind != kindObject {
			return VerifiedBundle{}, fmt.Errorf("%w: missing selection for %q", ErrInvalidBundle, pid)
		}
		sb, ok1 := sel.getString("base_sha256")
		sc, ok2 := sel.getString("clock_reset_sha256")
		sct, ok3 := sel.getString("control_build_id")
		sif, ok4 := sel.getString("interface_sha256")
		sp, ok5 := sel.getString("persona_sha256")
		spof, ok6 := sel.getString("pof0_hash")
		sqdb, ok7 := sel.getString("root_qdb_sha256")
		shw, ok8 := sel.getUint64("hardware_id")
		if !ok1 || sb != shellSHA || !ok2 || sc != crSHA || !ok3 || sct != ctrlID ||
			!ok4 || sif != ifaceSHA || !ok5 || sp != psha || !ok6 || spof != pofHash ||
			!ok7 || sqdb != rootQDB || !ok8 || shw != hwid {
			return VerifiedBundle{}, fmt.Errorf("%w: selection binding mismatch for %q", ErrInvalidBundle, pid)
		}
		rbfBytes, okRbf := members[pfile]
		if !okRbf || uint64(len(rbfBytes)) != psize || sha256Hex(rbfBytes) != psha {
			return VerifiedBundle{}, fmt.Errorf("%w: persona %q RBF mismatch", ErrInvalidBundle, pfile)
		}
	}
	if !sawIdle || len(seenIDs) != len(recordPersonas) {
		return VerifiedBundle{}, fmt.Errorf("%w: persona set differs from build-inputs.json", ErrInvalidBundle)
	}
	for pid := range seenIDs {
		if _, ok := recordPersonas[pid]; !ok {
			return VerifiedBundle{}, fmt.Errorf("%w: persona %q absent from build-inputs.json", ErrInvalidBundle, pid)
		}
	}

	// Verify timing-signoff.json.
	ts, err := parseStrictJSONObject(tsRaw)
	if err != nil {
		return VerifiedBundle{}, err
	}
	tsFmt, okTF := ts.getUint64("format")
	tsContract, okTC := ts.getString("contract")
	admitted, okAdm := ts.getBool("package_timing_admission")
	if !okTF || tsFmt != 1 || !okTC || tsContract != contractName || !okAdm || !admitted || checkPof0(ts, pofRegion, pofHash) != nil {
		return VerifiedBundle{}, fmt.Errorf("%w: timing-signoff.json rejected package", ErrInvalidBundle)
	}
	revs, okRevs := ts.field("revisions")
	if !okRevs || revs.kind != kindObject || len(revs.obj) != len(seenIDs)+1 {
		return VerifiedBundle{}, fmt.Errorf("%w: timing-signoff revisions mismatch", ErrInvalidBundle)
	}
	expectedRevs := []string{"pr_base_b2"}
	for pid := range seenIDs {
		expectedRevs = append(expectedRevs, "persona_"+pid+"_b2")
	}
	for _, rname := range expectedRevs {
		row, okR := revs.field(rname)
		if !okR || row.kind != kindObject {
			return VerifiedBundle{}, fmt.Errorf("%w: missing timing revision %q", ErrInvalidBundle, rname)
		}
		st, okS := row.getString("status")
		rows, okN := row.getUint64("sta_rows")
		neg, okNeg := row.getUint64("sta_negative_rows")
		slack, okSl := row.getFloat("sta_worst_slack")
		if !okS || st != "pass" || !okN || rows == 0 || !okNeg || neg != 0 || !okSl || slack < 0 || checkPof0(row, pofRegion, pofHash) != nil {
			return VerifiedBundle{}, fmt.Errorf("%w: STA failed for %q", ErrInvalidBundle, rname)
		}
		if rname != "pr_base_b2" {
			reused, okRu := row.getBool("root_partition_reused")
			integ, okIn := row.getString("integrity")
			if !okRu || !reused || !okIn || integ != "OK" {
				return VerifiedBundle{}, fmt.Errorf("%w: reuse/integrity failed for %q", ErrInvalidBundle, rname)
			}
		}
	}

	// Verify exact file set (optional signature.json).
	sigRaw, hasSig := members["signature.json"]
	if hasSig {
		expectedFiles["signature.json"] = struct{}{}
	}
	if len(members) != len(expectedFiles) {
		return VerifiedBundle{}, fmt.Errorf("%w: unexpected bundle member files", ErrInvalidBundle)
	}
	for name := range members {
		if _, ok := expectedFiles[name]; !ok {
			return VerifiedBundle{}, fmt.Errorf("%w: unexpected bundle member %q", ErrInvalidBundle, name)
		}
	}

	var sigKeyID string
	biSHA := sha256Hex(biRaw)
	tsSHA := sha256Hex(tsRaw)
	if hasSig {
		sigDoc, err := parseStrictJSONObject(sigRaw)
		if err != nil {
			return VerifiedBundle{}, err
		}
		if len(sigDoc.obj) != 7 {
			return VerifiedBundle{}, fmt.Errorf("%w: invalid signature.json schema", ErrInvalidSignature)
		}
		sFmt, ok1 := sigDoc.getUint64("format")
		sAlg, ok2 := sigDoc.getString("algorithm")
		sKID, ok3 := sigDoc.getString("key_id")
		sPkg, ok4 := sigDoc.getString("package_id")
		sBI, ok5 := sigDoc.getString("build_inputs_sha256")
		sTS, ok6 := sigDoc.getString("timing_signoff_sha256")
		sB64, ok7 := sigDoc.getString("signature")
		if !ok1 || sFmt != 1 || !ok2 || sAlg != "ed25519" || !ok3 || !isLowerHex(sKID, 16) ||
			!ok4 || sPkg != pkgID || !ok5 || sBI != biSHA || !ok6 || sTS != tsSHA || !ok7 {
			return VerifiedBundle{}, fmt.Errorf("%w: signature metadata or digest bindings differ", ErrInvalidSignature)
		}
		rawSig, err := base64.StdEncoding.DecodeString(sB64)
		if err != nil || len(rawSig) != ed25519.SignatureSize {
			return VerifiedBundle{}, fmt.Errorf("%w: invalid Ed25519 signature encoding", ErrInvalidSignature)
		}
		sigKeyID = sKID
		if opts.RequireSignature || len(opts.TrustedKeys) > 0 {
			if len(opts.TrustedKeys) == 0 {
				return VerifiedBundle{}, fmt.Errorf("%w: no trusted public keys configured", ErrInvalidSignature)
			}
			msg := SigningPayload(pkgID, biSHA, tsSHA)
			verified := false
			for _, pub := range opts.TrustedKeys {
				if KeyID(pub) == sKID && ed25519.Verify(pub, msg, rawSig) {
					verified = true
					break
				}
			}
			if !verified {
				return VerifiedBundle{}, fmt.Errorf("%w: unknown or non-matching signing key %s", ErrInvalidSignature, sKID)
			}
		}
	} else if opts.RequireSignature || len(opts.TrustedKeys) > 0 {
		return VerifiedBundle{}, ErrSignatureRequired
	}

	return VerifiedBundle{
		Info: protocol.HdmiPrShellBundleInfo{
			PackageID:      pkgID,
			BuildID:        buildID,
			ControlBuildID: ctrlID,
			Personas:       personaNames,
			Signed:         hasSig,
			SignatureKeyID: sigKeyID,
			Source:         sourceLabel,
		},
		Members: members,
	}, nil
}

// BuildTestArchive produces a deterministic 0444 ustar tar archive from a
// verified or synthetic member map (intended for tests).
func BuildTestArchive(members map[string][]byte) ([]byte, error) {
	names := make([]string, 0, len(members))
	for name := range members {
		names = append(names, name)
	}
	sort.Strings(names)
	var out bytes.Buffer
	tw := tar.NewWriter(&out)
	for _, name := range names {
		data := members[name]
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Mode:     0o444,
			Size:     int64(len(data)),
			Typeflag: tar.TypeReg,
			Format:   tar.FormatUSTAR,
		}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(data); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}
