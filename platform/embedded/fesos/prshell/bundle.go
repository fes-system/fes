// SPDX-License-Identifier: GPL-3.0-or-later

package prshell

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"path"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/protocol"
)

const (
	// MaxArchiveSize bounds .fhshell tar uploads and total unpacked bundle bytes.
	MaxArchiveSize int64 = 64 << 20
	// MaxBundleFileBytes bounds any single member inside an HDMI+PR shell bundle.
	MaxBundleFileBytes int64 = 33554432
	// MaxJSONBytes bounds JSON metadata files in a bundle.
	MaxJSONBytes int64 = 1 << 20

	contractName           = "de25-hdmi-pr-shell-v1"
	bundleKind             = "de25-hdmi-pr-shell-bundle"
	platformName           = "de25-nano"
	deviceName             = "A5EB013BB23BE4SCS"
	programmingProfileName = "de25-linux-computer-v1"
	expectedRegionID       = "0x01000000"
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
	ErrInvalidBundle     = errors.New("prshell: invalid bundle")
	ErrBundleNotFound    = errors.New("prshell: bundle not found")
	ErrBundleSelected    = errors.New("prshell: cannot remove selected bundle")
	ErrBundleInUse       = errors.New("prshell: cannot remove active bundle")
	ErrNoSelection       = errors.New("prshell: no bundle is selected")
	ErrSignatureRequired = errors.New("prshell: signature required")
	ErrInvalidSignature  = errors.New("prshell: signature verification failed")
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
	"quartus_qdb_sha256":       {},
	"quartus_qsf_sha256":       {},
}

// VerifyOptions controls optional Ed25519 trust policy verification.
type VerifyOptions struct {
	TrustedKeys      []ed25519.PublicKey
	RequireSignature bool
}

// Persona describes one partially reconfigurable slot persona in a sealed bundle.
type Persona struct {
	ID         string
	CoreID     string
	File       string
	SHA256     string
	Size       uint64
	HardwareID uint32
	Capture    string
	Payload    []byte
}

// Bundle holds one cryptographically verified DE25 persistent HDMI+PR shell bundle.
type Bundle struct {
	Info           protocol.HdmiPrShellBundleInfo
	BuildID        string
	ControlBuildID string
	PackageID      string
	ControlWords   [4]uint32
	ShellFile      string
	ShellSHA256    string
	ShellSize        uint64
	ShellPayload     []byte
	HasCoherentArena bool
	Personas         []Persona
	Members        map[string][]byte
}

// FindPersona resolves a persona by persona ID ("idle", "zx81", ...) or core ID ("fes.menu", "fes.zx81", ...).
func (b *Bundle) FindPersona(idOrCore string) (*Persona, bool) {
	if b == nil || idOrCore == "" {
		return nil, false
	}
	for i := range b.Personas {
		if b.Personas[i].ID == idOrCore || b.Personas[i].CoreID == idOrCore {
			return &b.Personas[i], true
		}
	}
	return nil, false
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

type jsonParser struct {
	input []byte
	pos   int
}

func parseStrictJSONObject(data []byte) (jsonVal, error) {
	if int64(len(data)) > MaxJSONBytes {
		return jsonVal{}, fmt.Errorf("%w: metadata exceeds 1 MiB", ErrInvalidBundle)
	}
	p := &jsonParser{input: data}
	p.skipWS()
	v, err := p.parseValue(0)
	if err != nil {
		return jsonVal{}, err
	}
	p.skipWS()
	if p.pos != len(p.input) {
		return jsonVal{}, fmt.Errorf("%w: trailing JSON data", ErrInvalidBundle)
	}
	if v.kind != kindObject {
		return jsonVal{}, fmt.Errorf("%w: expected JSON object", ErrInvalidBundle)
	}
	return v, nil
}

func (p *jsonParser) skipWS() {
	for p.pos < len(p.input) {
		switch p.input[p.pos] {
		case ' ', '\n', '\r', '\t':
			p.pos++
		default:
			return
		}
	}
}

func (p *jsonParser) parseValue(level int) (jsonVal, error) {
	if p.pos >= len(p.input) {
		return jsonVal{}, fmt.Errorf("%w: missing JSON value", ErrInvalidBundle)
	}
	switch p.input[p.pos] {
	case '{':
		return p.parseObject(level + 1)
	case '[':
		return p.parseArray(level + 1)
	case '"':
		s, err := p.parseString()
		if err != nil {
			return jsonVal{}, err
		}
		return jsonVal{kind: kindString, s: s}, nil
	case 't':
		if bytes.HasPrefix(p.input[p.pos:], []byte("true")) {
			p.pos += 4
			return jsonVal{kind: kindBool, b: true}, nil
		}
	case 'f':
		if bytes.HasPrefix(p.input[p.pos:], []byte("false")) {
			p.pos += 5
			return jsonVal{kind: kindBool, b: false}, nil
		}
	case 'n':
		if bytes.HasPrefix(p.input[p.pos:], []byte("null")) {
			p.pos += 4
			return jsonVal{kind: kindNull}, nil
		}
	default:
		if p.input[p.pos] == '-' || (p.input[p.pos] >= '0' && p.input[p.pos] <= '9') {
			return p.parseNumber()
		}
	}
	return jsonVal{}, fmt.Errorf("%w: invalid JSON value", ErrInvalidBundle)
}

func (p *jsonParser) parseObject(level int) (jsonVal, error) {
	if level > 16 {
		return jsonVal{}, fmt.Errorf("%w: object nesting exceeds 16", ErrInvalidBundle)
	}
	p.pos++
	p.skipWS()
	out := jsonVal{kind: kindObject}
	if p.pos < len(p.input) && p.input[p.pos] == '}' {
		p.pos++
		return out, nil
	}
	seen := map[string]struct{}{}
	for {
		if p.pos >= len(p.input) || p.input[p.pos] != '"' {
			return jsonVal{}, fmt.Errorf("%w: object key must be string", ErrInvalidBundle)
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
		if p.pos >= len(p.input) || p.input[p.pos] != ':' {
			return jsonVal{}, fmt.Errorf("%w: missing JSON colon", ErrInvalidBundle)
		}
		p.pos++
		p.skipWS()
		val, err := p.parseValue(level)
		if err != nil {
			return jsonVal{}, err
		}
		out.obj = append(out.obj, jsonEntry{key: key, val: val})
		p.skipWS()
		if p.pos >= len(p.input) {
			return jsonVal{}, fmt.Errorf("%w: unterminated JSON object", ErrInvalidBundle)
		}
		if p.input[p.pos] == '}' {
			p.pos++
			return out, nil
		}
		if p.input[p.pos] != ',' {
			return jsonVal{}, fmt.Errorf("%w: missing JSON comma", ErrInvalidBundle)
		}
		p.pos++
		p.skipWS()
	}
}

func (p *jsonParser) parseArray(level int) (jsonVal, error) {
	if level > 16 {
		return jsonVal{}, fmt.Errorf("%w: array nesting exceeds 16", ErrInvalidBundle)
	}
	p.pos++
	p.skipWS()
	out := jsonVal{kind: kindArray}
	if p.pos < len(p.input) && p.input[p.pos] == ']' {
		p.pos++
		return out, nil
	}
	for {
		val, err := p.parseValue(level)
		if err != nil {
			return jsonVal{}, err
		}
		out.arr = append(out.arr, val)
		p.skipWS()
		if p.pos >= len(p.input) {
			return jsonVal{}, fmt.Errorf("%w: unterminated JSON array", ErrInvalidBundle)
		}
		if p.input[p.pos] == ']' {
			p.pos++
			return out, nil
		}
		if p.input[p.pos] != ',' {
			return jsonVal{}, fmt.Errorf("%w: missing JSON array comma", ErrInvalidBundle)
		}
		p.pos++
		p.skipWS()
	}
}

func (p *jsonParser) parseString() (string, error) {
	p.pos++
	var buf strings.Builder
	for p.pos < len(p.input) {
		b := p.input[p.pos]
		if b == '"' {
			p.pos++
			return buf.String(), nil
		}
		if b < 0x20 {
			return "", fmt.Errorf("%w: control character in JSON string", ErrInvalidBundle)
		}
		if b == '\\' {
			p.pos++
			if err := p.parseEscape(&buf); err != nil {
				return "", err
			}
			continue
		}
		if b < 0x80 {
			buf.WriteByte(b)
			p.pos++
			continue
		}
		r, size := utf8.DecodeRune(p.input[p.pos:])
		if r == utf8.RuneError && size == 1 {
			return "", fmt.Errorf("%w: invalid UTF-8 in JSON string", ErrInvalidBundle)
		}
		buf.WriteRune(r)
		p.pos += size
	}
	return "", fmt.Errorf("%w: unterminated JSON string", ErrInvalidBundle)
}

func (p *jsonParser) parseHex4() (rune, error) {
	if p.pos+4 > len(p.input) {
		return 0, fmt.Errorf("%w: short unicode escape", ErrInvalidBundle)
	}
	var out rune
	for i := 0; i < 4; i++ {
		c := p.input[p.pos+i]
		out <<= 4
		switch {
		case c >= '0' && c <= '9':
			out |= rune(c - '0')
		case c >= 'a' && c <= 'f':
			out |= rune(c - 'a' + 10)
		case c >= 'A' && c <= 'F':
			out |= rune(c - 'A' + 10)
		default:
			return 0, fmt.Errorf("%w: invalid unicode escape", ErrInvalidBundle)
		}
	}
	p.pos += 4
	return out, nil
}

func (p *jsonParser) parseEscape(buf *strings.Builder) error {
	if p.pos >= len(p.input) {
		return fmt.Errorf("%w: unterminated escape", ErrInvalidBundle)
	}
	c := p.input[p.pos]
	p.pos++
	switch c {
	case '"', '\\', '/':
		buf.WriteByte(c)
		return nil
	case 'b':
		buf.WriteByte('\b')
		return nil
	case 'f':
		buf.WriteByte('\f')
		return nil
	case 'n':
		buf.WriteByte('\n')
		return nil
	case 'r':
		buf.WriteByte('\r')
		return nil
	case 't':
		buf.WriteByte('\t')
		return nil
	case 'u':
		r, err := p.parseHex4()
		if err != nil {
			return err
		}
		if r >= 0xd800 && r <= 0xdbff {
			if p.pos+2 > len(p.input) || p.input[p.pos] != '\\' || p.input[p.pos+1] != 'u' {
				return fmt.Errorf("%w: lone high surrogate", ErrInvalidBundle)
			}
			p.pos += 2
			lo, err := p.parseHex4()
			if err != nil {
				return err
			}
			if lo < 0xdc00 || lo > 0xdfff {
				return fmt.Errorf("%w: invalid low surrogate", ErrInvalidBundle)
			}
			r = 0x10000 + ((r-0xd800)<<10 | (lo - 0xdc00))
		} else if r >= 0xdc00 && r <= 0xdfff {
			return fmt.Errorf("%w: unexpected low surrogate", ErrInvalidBundle)
		}
		buf.WriteRune(r)
		return nil
	default:
		return fmt.Errorf("%w: unsupported escape", ErrInvalidBundle)
	}
}

func (p *jsonParser) parseNumber() (jsonVal, error) {
	start := p.pos
	neg := false
	if p.input[p.pos] == '-' {
		neg = true
		p.pos++
	}
	if p.pos >= len(p.input) {
		return jsonVal{}, fmt.Errorf("%w: invalid number", ErrInvalidBundle)
	}
	if p.input[p.pos] == '0' {
		p.pos++
	} else if p.input[p.pos] >= '1' && p.input[p.pos] <= '9' {
		for p.pos < len(p.input) && p.input[p.pos] >= '0' && p.input[p.pos] <= '9' {
			p.pos++
		}
	} else {
		return jsonVal{}, fmt.Errorf("%w: invalid number", ErrInvalidBundle)
	}
	isFloat := false
	if p.pos < len(p.input) && p.input[p.pos] == '.' {
		isFloat = true
		p.pos++
		if p.pos >= len(p.input) || p.input[p.pos] < '0' || p.input[p.pos] > '9' {
			return jsonVal{}, fmt.Errorf("%w: invalid fraction", ErrInvalidBundle)
		}
		for p.pos < len(p.input) && p.input[p.pos] >= '0' && p.input[p.pos] <= '9' {
			p.pos++
		}
	}
	if p.pos < len(p.input) && (p.input[p.pos] == 'e' || p.input[p.pos] == 'E') {
		isFloat = true
		p.pos++
		if p.pos < len(p.input) && (p.input[p.pos] == '+' || p.input[p.pos] == '-') {
			p.pos++
		}
		if p.pos >= len(p.input) || p.input[p.pos] < '0' || p.input[p.pos] > '9' {
			return jsonVal{}, fmt.Errorf("%w: invalid exponent", ErrInvalidBundle)
		}
		for p.pos < len(p.input) && p.input[p.pos] >= '0' && p.input[p.pos] <= '9' {
			p.pos++
		}
	}
	raw := string(p.input[start:p.pos])
	if isFloat {
		f, err := strconv.ParseFloat(raw, 64)
		if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
			return jsonVal{}, fmt.Errorf("%w: non-finite float", ErrInvalidBundle)
		}
		return jsonVal{kind: kindFloat, f: f}, nil
	}
	if neg {
		i, err := strconv.ParseInt(raw, 10, 64)
		if err != nil {
			return jsonVal{}, fmt.Errorf("%w: invalid signed integer", ErrInvalidBundle)
		}
		return jsonVal{kind: kindInt, i: i}, nil
	}
	u, err := strconv.ParseUint(raw, 10, 64)
	if err != nil {
		return jsonVal{}, fmt.Errorf("%w: invalid unsigned integer", ErrInvalidBundle)
	}
	return jsonVal{kind: kindUint, u: u}, nil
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

func isDesignV1Input(p string) bool {
	base := path.Base(p)
	if base == "toolchain.lock" || base == "quartus.lock" {
		return false
	}
	_, excluded := nonDesignV1Inputs[p]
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

type memberDigest struct {
	size   uint64
	sha256 string
	data   []byte
}

type boundedArchiveReader struct {
	ctx       context.Context
	r         io.Reader
	remaining int64
	totalRead int64
	stalled   int
}

func (b *boundedArchiveReader) Read(p []byte) (int, error) {
	runtime.Gosched()
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	if b.remaining <= 0 {
		return 0, io.EOF
	}
	if int64(len(p)) > b.remaining {
		p = p[:b.remaining]
	}
	n, err := b.r.Read(p)
	if n < 0 || n > len(p) {
		return 0, fmt.Errorf("%w: invalid reader count", ErrInvalidBundle)
	}
	b.remaining -= int64(n)
	b.totalRead += int64(n)
	if n == 0 && err == nil {
		b.stalled++
		if b.stalled >= 100 {
			return 0, io.ErrNoProgress
		}
	} else {
		b.stalled = 0
	}
	return n, err
}

func sha256HexChunked(data []byte) string {
	h := sha256.New()
	for off := 0; off < len(data); off += 64 << 10 {
		end := min(off+(64<<10), len(data))
		_, _ = h.Write(data[off:end])
		runtime.Gosched()
	}
	return hex.EncodeToString(h.Sum(nil))
}

func streamTarMember(ctx context.Context, tr *tar.Reader, name string, size int64, keepBytes bool, scratch []byte) ([]byte, string, error) {
	h := sha256.New()
	var out []byte
	if keepBytes {
		out = make([]byte, size)
	}
	var readBytes int64
	for readBytes < size {
		runtime.Gosched()
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		want := int(min(size-readBytes, int64(len(scratch))))
		var buf []byte
		if keepBytes {
			buf = out[readBytes : readBytes+int64(want)]
		} else {
			buf = scratch[:want]
		}
		n, err := tr.Read(buf)
		if n > 0 {
			_, _ = h.Write(buf[:n])
			readBytes += int64(n)
		}
		if err != nil {
			if errors.Is(err, io.EOF) && readBytes == size {
				break
			}
			return nil, "", fmt.Errorf("%w: failed reading tar member %q: %v", ErrInvalidBundle, name, err)
		}
	}
	var extra [1]byte
	if n, _ := tr.Read(extra[:]); n != 0 {
		return nil, "", fmt.Errorf("%w: tar member %q exceeded declared size", ErrInvalidBundle, name)
	}
	return out, hex.EncodeToString(h.Sum(nil)), nil
}

// VerifyArchive validates a canonical uncompressed ustar .fhshell archive from reader
// and retains all verified member payloads in the returned Bundle.
func VerifyArchive(ctx context.Context, length int64, reader io.Reader, opts VerifyOptions, sourceLabel string) (*Bundle, error) {
	return verifyArchiveStream(ctx, length, reader, opts, sourceLabel, true)
}

// VerifyArchiveMetadata streams and cryptographically verifies a canonical ustar
// .fhshell archive in bounded <=64 KiB chunks without retaining large .rbf payloads.
func VerifyArchiveMetadata(ctx context.Context, length int64, reader io.Reader, opts VerifyOptions, sourceLabel string) (*Bundle, error) {
	return verifyArchiveStream(ctx, length, reader, opts, sourceLabel, false)
}

func verifyArchiveStream(ctx context.Context, length int64, reader io.Reader, opts VerifyOptions, sourceLabel string, keepPayloads bool) (*Bundle, error) {
	if ctx == nil || reader == nil {
		return nil, fmt.Errorf("%w: missing archive input", ErrInvalidBundle)
	}
	if length < 1 || length > MaxArchiveSize {
		return nil, fmt.Errorf("%w: archive length out of bounds", ErrInvalidBundle)
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	br := &boundedArchiveReader{ctx: ctx, r: reader, remaining: length + 1}
	tr := tar.NewReader(br)
	members := map[string]memberDigest{}
	scratch := make([]byte, 64<<10)
	var unpacked int64
	for {
		runtime.Gosched()
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%w: invalid tar archive: %v", ErrInvalidBundle, err)
		}
		if !validSafeFilename(hdr.Name) {
			return nil, fmt.Errorf("%w: invalid tar member name %q", ErrInvalidBundle, hdr.Name)
		}
		if _, dup := members[hdr.Name]; dup {
			return nil, fmt.Errorf("%w: duplicate tar member %q", ErrInvalidBundle, hdr.Name)
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			return nil, fmt.Errorf("%w: tar member %q is not a regular file", ErrInvalidBundle, hdr.Name)
		}
		if hdr.Mode&0o777 != 0o444 {
			return nil, fmt.Errorf("%w: tar member %q lacks 0444 permissions", ErrInvalidBundle, hdr.Name)
		}
		if hdr.Size <= 0 || hdr.Size > MaxBundleFileBytes {
			return nil, fmt.Errorf("%w: tar member %q size out of bounds", ErrInvalidBundle, hdr.Name)
		}
		isJSON := strings.HasSuffix(hdr.Name, ".json")
		if isJSON && hdr.Size > MaxJSONBytes {
			return nil, fmt.Errorf("%w: JSON metadata %q exceeds %d bytes", ErrInvalidBundle, hdr.Name, MaxJSONBytes)
		}
		unpacked += hdr.Size
		if unpacked > MaxArchiveSize {
			return nil, fmt.Errorf("%w: unpacked archive exceeds 64 MiB", ErrInvalidBundle)
		}
		data, digest, err := streamTarMember(ctx, tr, hdr.Name, hdr.Size, isJSON || keepPayloads, scratch)
		if err != nil {
			return nil, err
		}
		members[hdr.Name] = memberDigest{
			size:   uint64(hdr.Size),
			sha256: digest,
			data:   data,
		}
	}
	for {
		n, err := br.Read(scratch)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if n == 0 && br.remaining <= 0 {
			break
		}
	}
	if br.totalRead != length {
		return nil, fmt.Errorf("%w: uploaded length differs from declared length", ErrInvalidBundle)
	}
	if len(members) == 0 {
		return nil, fmt.Errorf("%w: empty .fhshell archive", ErrInvalidBundle)
	}
	return verifyMemberMap(members, opts, sourceLabel, keepPayloads)
}

// VerifyDir opens and validates an unpacked sealed bundle directory under fsys.
func VerifyDir(fsys fs.FS, dir string, opts VerifyOptions, sourceLabel string) (*Bundle, error) {
	if fsys == nil {
		return nil, fmt.Errorf("%w: missing filesystem", ErrInvalidBundle)
	}
	cleaned := path.Clean(strings.TrimLeft(dir, "/"))
	if !fs.ValidPath(cleaned) {
		return nil, fmt.Errorf("%w: invalid bundle directory %q", ErrInvalidBundle, dir)
	}
	entries, err := fs.ReadDir(fsys, cleaned)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, ErrBundleNotFound
		}
		return nil, err
	}
	members := make(map[string][]byte, len(entries))
	var total int64
	for _, entry := range entries {
		name := entry.Name()
		if !validSafeFilename(name) || entry.IsDir() {
			continue
		}
		memberPath := name
		if cleaned != "." {
			memberPath = cleaned + "/" + name
		}
		f, err := fsys.Open(memberPath)
		if err != nil {
			return nil, err
		}
		st, statErr := f.Stat()
		if statErr != nil {
			_ = f.Close()
			return nil, statErr
		}
		if st.IsDir() || st.Size() <= 0 || st.Size() > MaxBundleFileBytes {
			_ = f.Close()
			return nil, fmt.Errorf("%w: entry %q size out of bounds", ErrInvalidBundle, name)
		}
		total += st.Size()
		if total > MaxArchiveSize {
			_ = f.Close()
			return nil, fmt.Errorf("%w: bundle exceeds 64 MiB bound", ErrInvalidBundle)
		}
		data, readErr := io.ReadAll(io.LimitReader(f, st.Size()+1))
		_ = f.Close()
		if readErr != nil || int64(len(data)) != st.Size() {
			return nil, fmt.Errorf("%w: failed reading %q", ErrInvalidBundle, name)
		}
		members[name] = data
	}
	if len(members) == 0 {
		return nil, ErrBundleNotFound
	}
	return verifyMembers(members, opts, sourceLabel)
}

func verifyMembers(raw map[string][]byte, opts VerifyOptions, sourceLabel string) (*Bundle, error) {
	members := make(map[string]memberDigest, len(raw))
	for name, data := range raw {
		members[name] = memberDigest{
			size:   uint64(len(data)),
			sha256: sha256HexChunked(data),
			data:   data,
		}
	}
	return verifyMemberMap(members, opts, sourceLabel, true)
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
// JSON object. Test fixtures use it; verification also binds the object to
// build-inputs.json.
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

func verifyMemberMap(members map[string]memberDigest, opts VerifyOptions, sourceLabel string, keepPayloads bool) (*Bundle, error) {
	biMem, okBI := members["build-inputs.json"]
	manMem, okMan := members["manifest.json"]
	tsMem, okTS := members["timing-signoff.json"]
	if !okBI || !okMan || !okTS {
		return nil, fmt.Errorf("%w: bundle missing required JSON metadata", ErrInvalidBundle)
	}
	biRaw, manRaw, tsRaw := biMem.data, manMem.data, tsMem.data
	derivedBuildID, recordPersonas, record, err := verifyBuildInputsRecord(biRaw)
	if err != nil {
		return nil, err
	}
	man, err := parseStrictJSONObject(manRaw)
	if err != nil {
		return nil, err
	}
	fmtVer, okFmt := man.getUint64("format")
	kind, okKind := man.getString("kind")
	contract, okContract := man.getString("contract")
	dev, okDev := man.getString("device")
	prof, okProf := man.getString("programming_profile")
	if okFmt && fmtVer == 1 {
		return nil, fmt.Errorf("%w: manifest format 1 is no longer accepted; format 2 derives control_build_id from the static shell identity", ErrInvalidBundle)
	}
	if !okFmt || fmtVer != bundleFormat || !okKind || kind != bundleKind ||
		!okContract || contract != contractName || !okDev || dev != deviceName ||
		!okProf || prof != programmingProfileName {
		return nil, fmt.Errorf("%w: manifest header or contract mismatch", ErrInvalidBundle)
	}
	buildID, okBID := man.getString("build_id")
	ctrlID, okCID := man.getString("control_build_id")
	pkgID, okPID := man.getString("package_id")
	rootQDB, okQDB := man.getString("root_qdb_sha256")
	ifaceSHA, okIf := man.getString("interface_sha256")
	crSHA, okCR := man.getString("clock_reset_sha256")
	staticShell, okSS := man.field("static_shell")
	if !okSS {
		return nil, fmt.Errorf("%w: manifest static_shell keys differ from schema", ErrInvalidBundle)
	}
	wantCtrlID, err := staticShellControlBuildID(staticShell, record)
	if err != nil {
		return nil, err
	}
	if okCID && isNonZeroLowerHex32(ctrlID) && ctrlID != wantCtrlID {
		return nil, fmt.Errorf("%w: manifest control_build_id differs from its static shell identity", ErrInvalidBundle)
	}
	if !okBID || !isNonZeroLowerHex32(buildID) || buildID != derivedBuildID ||
		!okCID || ctrlID != wantCtrlID || !isNonZeroLowerHex32(ctrlID) ||
		!okPID || !isLowerHex(pkgID, 64) ||
		!okQDB || !isLowerHex(rootQDB, 64) ||
		!okIf || ifaceSHA != expectedInterfaceSHA ||
		!okCR || crSHA != expectedClockResetSHA {
		return nil, fmt.Errorf("%w: manifest identities differ from contract", ErrInvalidBundle)
	}
	ctrlWords, err := ParseBuildWords(ctrlID)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrInvalidBundle, err)
	}

	payload := jsonVal{kind: kindObject}
	for _, entry := range man.obj {
		if entry.key != "package_id" {
			payload.obj = append(payload.obj, entry)
		}
	}
	manCanon, err := canonicalJSON(payload, true)
	if err != nil {
		return nil, err
	}
	if domainDigest("fes-hdmi-pr-shell-bundle-v1", manCanon) != pkgID {
		return nil, fmt.Errorf("%w: manifest package_id mismatch", ErrInvalidBundle)
	}

	pof0, okPof := man.field("pof0")
	if !okPof || pof0.kind != kindObject {
		return nil, fmt.Errorf("%w: manifest pof0 missing", ErrInvalidBundle)
	}
	pofRegion, okPR := pof0.getString("region_id")
	pofHash, okPH := pof0.getString("hash")
	if !okPR || pofRegion != expectedRegionID || !okPH || !isLowerHex(pofHash, 64) {
		return nil, fmt.Errorf("%w: invalid manifest POF0", ErrInvalidBundle)
	}

	csr, okCSR := man.field("csr_offsets")
	if !okCSR || csr.kind != kindObject {
		return nil, fmt.Errorf("%w: manifest csr_offsets missing", ErrInvalidBundle)
	}
	cPR, ok1 := csr.getString("fes_pr_control")
	cComp, ok2 := csr.getString("fes_pr_bridge_computer")
	cWin, ok3 := csr.getString("fes_pr_bridge_win_ctrl")
	if !ok1 || cPR != "0x10700" || !ok2 || cComp != "0x10300" || !ok3 || cWin != "0x10400" {
		return nil, fmt.Errorf("%w: manifest csr_offsets mismatch", ErrInvalidBundle)
	}
	var hasCoherentArena bool
	if _, hasCoh := csr.field("fes_coherent_arena"); hasCoh {
		cCoh, ok := csr.getString("fes_coherent_arena")
		if !ok || cCoh != "0x10800" {
			return nil, fmt.Errorf("%w: manifest csr_offsets fes_coherent_arena mismatch", ErrInvalidBundle)
		}
		hasCoherentArena = true
	}
	if _, hasMMIO := csr.field("fes_appcore_mmio"); hasMMIO {
		cMMIO, ok := csr.getString("fes_appcore_mmio")
		if !ok || cMMIO != "0x20000" {
			return nil, fmt.Errorf("%w: manifest csr_offsets fes_appcore_mmio mismatch", ErrInvalidBundle)
		}
	}

	shellObj, okSh := man.field("shell")
	if !okSh || shellObj.kind != kindObject {
		return nil, fmt.Errorf("%w: manifest shell descriptor missing", ErrInvalidBundle)
	}
	shellFile, okSF := shellObj.getString("file")
	shellSHA, okSS := shellObj.getString("sha256")
	shellSize, okSZ := shellObj.getUint64("size")
	if !okSF || shellFile != "shell.core.rbf" || !okSS || !isLowerHex(shellSHA, 64) || !okSZ || shellSize == 0 {
		return nil, fmt.Errorf("%w: invalid shell descriptor", ErrInvalidBundle)
	}
	shMem, hasShell := members[shellFile]
	runtime.Gosched()
	if !hasShell || shMem.size != shellSize || shMem.sha256 != shellSHA {
		return nil, fmt.Errorf("%w: shell.core.rbf digest or size mismatch", ErrInvalidBundle)
	}
	var shellBytes []byte
	if keepPayloads {
		shellBytes = shMem.data
	}

	personasVal, okPV := man.field("personas")
	if !okPV || personasVal.kind != kindArray || len(personasVal.arr) == 0 {
		return nil, fmt.Errorf("%w: manifest declares no personas", ErrInvalidBundle)
	}
	expectedFiles := map[string]struct{}{
		"manifest.json":       {},
		"build-inputs.json":   {},
		"timing-signoff.json": {},
		"shell.core.rbf":      {},
	}
	personaNames := make([]string, 0, len(personasVal.arr))
	personas := make([]Persona, 0, len(personasVal.arr))
	seenIDs := map[string]struct{}{}
	sawIdle := false
	for _, entry := range personasVal.arr {
		if entry.kind != kindObject {
			return nil, fmt.Errorf("%w: invalid persona entry", ErrInvalidBundle)
		}
		pid, okA := entry.getString("id")
		cid, okB := entry.getString("core_id")
		pfile, okC := entry.getString("file")
		psha, okD := entry.getString("sha256")
		psize, okE := entry.getUint64("size")
		hwid, okF := entry.getUint64("hardware_id")
		if !okA || pid == "" || !okB || cid == "" || !okC || !validSafeFilename(pfile) ||
			!okD || !isLowerHex(psha, 64) || !okE || psize == 0 || !okF || hwid == 0 || hwid > 0xffffffff {
			return nil, fmt.Errorf("%w: invalid persona metadata", ErrInvalidBundle)
		}
		var capture string
		if capVal, hasCap := entry.field("capture"); hasCap {
			if capVal.kind != kindString {
				return nil, fmt.Errorf("%w: persona capture field must be a string for %q", ErrInvalidBundle, pid)
			}
			capture = capVal.s
			if capture != "" && capture != "de25-native" && capture != "pc386-native" {
				return nil, fmt.Errorf("%w: unsupported persona capture value %q for %q", ErrInvalidBundle, capture, pid)
			}
			if capture != "" && (pid == "idle" || uint32(hwid) == IdlePersonaID) {
				return nil, fmt.Errorf("%w: idle persona cannot declare capture", ErrInvalidBundle)
			}
		}
		if _, dup := seenIDs[pid]; dup {
			return nil, fmt.Errorf("%w: duplicate persona %q", ErrInvalidBundle, pid)
		}
		seenIDs[pid] = struct{}{}
		personaNames = append(personaNames, pid)
		if _, dupFile := expectedFiles[pfile]; dupFile {
			return nil, fmt.Errorf("%w: colliding persona file %q", ErrInvalidBundle, pfile)
		}
		expectedFiles[pfile] = struct{}{}
		if pid == "idle" {
			if uint32(hwid) != IdlePersonaID {
				return nil, fmt.Errorf("%w: idle hardware_id mismatch", ErrInvalidBundle)
			}
			sawIdle = true
		}
		sel, okSel := entry.field("selection")
		if !okSel || sel.kind != kindObject {
			return nil, fmt.Errorf("%w: missing selection for %q", ErrInvalidBundle, pid)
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
			return nil, fmt.Errorf("%w: selection binding mismatch for %q", ErrInvalidBundle, pid)
		}
		pMem, okRbf := members[pfile]
		runtime.Gosched()
		if !okRbf || pMem.size != psize || pMem.sha256 != psha {
			return nil, fmt.Errorf("%w: persona %q RBF mismatch", ErrInvalidBundle, pfile)
		}
		var rbfBytes []byte
		if keepPayloads {
			rbfBytes = pMem.data
		}
		personas = append(personas, Persona{
			ID:         pid,
			CoreID:     cid,
			File:       pfile,
			SHA256:     psha,
			Size:       psize,
			HardwareID: uint32(hwid),
			Capture:    capture,
			Payload:    rbfBytes,
		})
	}
	if !sawIdle || len(seenIDs) != len(recordPersonas) {
		return nil, fmt.Errorf("%w: persona set differs from build-inputs.json", ErrInvalidBundle)
	}
	for pid := range seenIDs {
		if _, ok := recordPersonas[pid]; !ok {
			return nil, fmt.Errorf("%w: persona %q absent from build-inputs.json", ErrInvalidBundle, pid)
		}
	}

	ts, err := parseStrictJSONObject(tsRaw)
	if err != nil {
		return nil, err
	}
	tsFmt, okTF := ts.getUint64("format")
	tsContract, okTC := ts.getString("contract")
	admitted, okAdm := ts.getBool("package_timing_admission")
	if !okTF || tsFmt != 1 || !okTC || tsContract != contractName || !okAdm || !admitted || checkPof0(ts, pofRegion, pofHash) != nil {
		return nil, fmt.Errorf("%w: timing-signoff.json rejected package", ErrInvalidBundle)
	}
	revs, okRevs := ts.field("revisions")
	if !okRevs || revs.kind != kindObject || len(revs.obj) != len(seenIDs)+1 {
		return nil, fmt.Errorf("%w: timing-signoff revisions mismatch", ErrInvalidBundle)
	}
	expectedRevs := []string{"pr_base_b2"}
	for pid := range seenIDs {
		expectedRevs = append(expectedRevs, "persona_"+pid+"_b2")
	}
	for _, rname := range expectedRevs {
		row, okR := revs.field(rname)
		if !okR || row.kind != kindObject {
			return nil, fmt.Errorf("%w: missing timing revision %q", ErrInvalidBundle, rname)
		}
		st, okS := row.getString("status")
		rows, okN := row.getUint64("sta_rows")
		neg, okNeg := row.getUint64("sta_negative_rows")
		slack, okSl := row.getFloat("sta_worst_slack")
		if !okS || st != "pass" || !okN || rows == 0 || !okNeg || neg != 0 || !okSl || slack < 0 || checkPof0(row, pofRegion, pofHash) != nil {
			return nil, fmt.Errorf("%w: STA failed for %q", ErrInvalidBundle, rname)
		}
		if rname != "pr_base_b2" {
			reused, okRu := row.getBool("root_partition_reused")
			integ, okIn := row.getString("integrity")
			if !okRu || !reused || !okIn || integ != "OK" {
				return nil, fmt.Errorf("%w: reuse/integrity failed for %q", ErrInvalidBundle, rname)
			}
		}
	}

	sigMem, hasSig := members["signature.json"]
	sigRaw := sigMem.data
	if hasSig {
		expectedFiles["signature.json"] = struct{}{}
	}
	if len(members) != len(expectedFiles) {
		return nil, fmt.Errorf("%w: unexpected bundle member files", ErrInvalidBundle)
	}
	for name := range members {
		if _, ok := expectedFiles[name]; !ok {
			return nil, fmt.Errorf("%w: unexpected bundle member %q", ErrInvalidBundle, name)
		}
	}

	var sigKeyID string
	biSHA := sha256Hex(biRaw)
	tsSHA := sha256Hex(tsRaw)
	if hasSig {
		sigDoc, err := parseStrictJSONObject(sigRaw)
		if err != nil {
			return nil, err
		}
		if len(sigDoc.obj) != 7 {
			return nil, fmt.Errorf("%w: invalid signature.json schema", ErrInvalidSignature)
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
			return nil, fmt.Errorf("%w: signature metadata or digest bindings differ", ErrInvalidSignature)
		}
		rawSig, err := base64.StdEncoding.DecodeString(sB64)
		if err != nil || len(rawSig) != ed25519.SignatureSize {
			return nil, fmt.Errorf("%w: invalid Ed25519 signature encoding", ErrInvalidSignature)
		}
		sigKeyID = sKID
		if opts.RequireSignature || len(opts.TrustedKeys) > 0 {
			if len(opts.TrustedKeys) == 0 {
				return nil, fmt.Errorf("%w: no trusted public keys configured", ErrInvalidSignature)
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
				return nil, fmt.Errorf("%w: unknown or non-matching signing key %s", ErrInvalidSignature, sKID)
			}
		}
	} else if opts.RequireSignature || len(opts.TrustedKeys) > 0 {
		return nil, ErrSignatureRequired
	}

	var rawMembers map[string][]byte
	if keepPayloads {
		rawMembers = make(map[string][]byte, len(members))
		for name, m := range members {
			rawMembers[name] = m.data
		}
	}
	return &Bundle{
		Info: protocol.HdmiPrShellBundleInfo{
			PackageID:      pkgID,
			BuildID:        buildID,
			ControlBuildID: ctrlID,
			Personas:       personaNames,
			Signed:         hasSig,
			SignatureKeyID: sigKeyID,
			Source:         sourceLabel,
		},
		BuildID:        buildID,
		ControlBuildID: ctrlID,
		PackageID:      pkgID,
		ControlWords:   ctrlWords,
		ShellFile:      shellFile,
		ShellSHA256:    shellSHA,
		ShellSize:        shellSize,
		ShellPayload:     shellBytes,
		HasCoherentArena: hasCoherentArena,
		Personas:         personas,
		Members:        rawMembers,
	}, nil
}

// BuildTestArchive produces a canonical 0444 ustar tar archive from members for tests.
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
