package corepackage

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// EncodeFormat2Manifest encodes a validated format-2 Descriptor as deterministic
// UTF-8 TOML matching the Python package producer's canonical layout.
func EncodeFormat2Manifest(d Descriptor) ([]byte, error) {
	if d.Format != 2 {
		return nil, errors.New("core package: format-2 builder requires format 2")
	}
	if d.ROM != nil || d.ROMMap != nil || len(d.ROMs) != 0 || d.StaticExpansion != nil {
		return nil, errors.New("core package: format 2 cannot carry ROM or static-expansion fields")
	}
	if err := ValidateDescriptor(d); err != nil {
		return nil, err
	}

	var b strings.Builder
	b.WriteString("format = 2\n")
	if len(d.Interfaces) == 0 {
		b.WriteString("interfaces = []\n")
	}

	b.WriteString("\n[core]\n")
	writeTOMLStringKV(&b, "id", d.Core.ID)
	writeTOMLStringKV(&b, "name", d.Core.Name)
	writeTOMLStringKV(&b, "description", d.Core.Description)
	writeTOMLStringKV(&b, "version", d.Core.Version)
	if d.Core.System != "" {
		writeTOMLStringKV(&b, "system", d.Core.System)
	}

	b.WriteString("\n[target]\n")
	writeTOMLStringKV(&b, "platform", d.Target.Platform)
	writeTOMLStringKV(&b, "device", d.Target.Device)
	writeTOMLStringKV(&b, "programming_profile", d.Target.ProgrammingProfile)

	b.WriteString("\n[payload]\n")
	writeTOMLStringKV(&b, "file", d.Payload.File)
	writeTOMLIntKV(&b, "size", d.Payload.Size)
	writeTOMLStringKV(&b, "sha256", d.Payload.SHA256)

	b.WriteString("\n[abi]\n")
	writeTOMLStringKV(&b, "id", d.ABI.ID)
	writeTOMLIntKV(&b, "major", d.ABI.Major)
	writeTOMLIntKV(&b, "minor", d.ABI.Minor)

	for _, iface := range d.Interfaces {
		b.WriteString("\n[[interfaces]]\n")
		writeTOMLStringKV(&b, "id", iface.ID)
		writeTOMLIntKV(&b, "major", iface.Major)
		writeTOMLIntKV(&b, "minor", iface.Minor)
		b.WriteString("required = ")
		b.WriteString(strconv.FormatBool(iface.Required))
		b.WriteByte('\n')
	}

	b.WriteString("\n[build]\n")
	writeTOMLStringKV(&b, "id", d.Build.ID)
	writeTOMLStringKV(&b, "repository", d.Build.Repository)
	writeTOMLStringKV(&b, "revision", d.Build.Revision)
	writeTOMLStringKV(&b, "recipe_sha256", d.Build.RecipeSHA256)
	writeTOMLStringKV(&b, "toolchain", d.Build.Toolchain)

	if src := d.Source; src != nil {
		b.WriteString("\n[source]\n")
		writeTOMLStringKV(&b, "license", src.License)
		writeTOMLStringKV(&b, "repository", src.Repository)
		writeTOMLStringKV(&b, "revision", src.Revision)
		if src.UpstreamRepository != "" {
			writeTOMLStringKV(&b, "upstream_repository", src.UpstreamRepository)
			writeTOMLStringKV(&b, "upstream_revision", src.UpstreamRevision)
		}
		writeTOMLStringKV(&b, "notice", src.Notice)
	}

	encoded := []byte(b.String())
	if len(encoded) > MaxManifestSize {
		return nil, fmt.Errorf("core package: encoded manifest exceeds %d bytes", MaxManifestSize)
	}
	return encoded, nil
}

// BuildFormat2Archive validates descriptor and payload bytes, constructs a
// canonical restricted ustar .fcore archive, and verifies it via PrepareImport.
func BuildFormat2Archive(d Descriptor, payload []byte) ([]byte, Inspection, error) {
	if len(payload) < 1 || int64(len(payload)) > MaxPayloadSize {
		return nil, Inspection{}, fmt.Errorf("core package: payload size must be 1 through %d bytes", MaxPayloadSize)
	}
	sum := sha256.Sum256(payload)
	hexSum := hex.EncodeToString(sum[:])

	if d.Payload.File == "" {
		d.Payload.File = "core.rbf"
	}
	if d.Payload.Size == 0 {
		d.Payload.Size = int64(len(payload))
	}
	if d.Payload.SHA256 == "" {
		d.Payload.SHA256 = hexSum
	}
	if err := validateDescriptor(d, payload); err != nil {
		return nil, Inspection{}, err
	}
	manifest, err := EncodeFormat2Manifest(d)
	if err != nil {
		return nil, Inspection{}, err
	}

	manifestPad := (-len(manifest)) & 511
	payloadPad := (-len(payload)) & 511
	total := 512 + len(manifest) + manifestPad + 512 + len(payload) + payloadPad + 1024
	if total > MaxArchiveSize {
		return nil, Inspection{}, fmt.Errorf("core package: archive exceeds %d bytes", MaxArchiveSize)
	}

	var buf bytes.Buffer
	buf.Grow(total)
	buf.Write(canonicalHeader("manifest.toml", int64(len(manifest))))
	buf.Write(manifest)
	writeZeroPad(&buf, manifestPad)

	buf.Write(canonicalHeader("core.rbf", int64(len(payload))))
	buf.Write(payload)
	writeZeroPad(&buf, payloadPad)

	writeZeroPad(&buf, 1024)
	archive := buf.Bytes()

	prepared, err := PrepareImport(context.Background(), int64(len(archive)), bytes.NewReader(archive))
	if err != nil {
		return nil, Inspection{}, err
	}
	return archive, prepared.inspection.Clone(), nil
}

func writeZeroPad(buf *bytes.Buffer, n int) {
	if n <= 0 {
		return
	}
	var zeros [512]byte
	for n > 0 {
		step := min(n, len(zeros))
		buf.Write(zeros[:step])
		n -= step
	}
}

func writeTOMLStringKV(b *strings.Builder, key, val string) {
	b.WriteString(key)
	b.WriteString(" = ")
	writeTOMLString(b, val)
	b.WriteByte('\n')
}

func writeTOMLIntKV(b *strings.Builder, key string, val int64) {
	b.WriteString(key)
	b.WriteString(" = ")
	b.WriteString(strconv.FormatInt(val, 10))
	b.WriteByte('\n')
}

func writeTOMLString(b *strings.Builder, s string) {
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\b':
			b.WriteString(`\b`)
		case '\f':
			b.WriteString(`\f`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
}
