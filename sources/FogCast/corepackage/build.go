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
	if d.ROM != nil || d.ROMMap != nil || len(d.ROMs) != 0 || d.StaticExpansion != nil || d.Media != nil || d.Firmware != nil || d.CPU != nil {
		return nil, errors.New("core package: format 2 cannot carry ROM, static-expansion, media, firmware, or cpu fields")
	}
	return encodeBaseManifest(d)
}

// EncodeFormat6Manifest encodes a validated format-6 Descriptor as deterministic
// UTF-8 TOML with optional [media] and [firmware] slot declarations (ADR 0016).
func EncodeFormat6Manifest(d Descriptor) ([]byte, error) {
	if d.Format != 6 {
		return nil, errors.New("core package: format-6 builder requires format 6")
	}
	if d.ROM != nil || d.ROMMap != nil || len(d.ROMs) != 0 || d.StaticExpansion != nil {
		return nil, errors.New("core package: format 6 cannot carry ROM or static-expansion fields")
	}
	return encodeBaseManifest(d)
}

func encodeBaseManifest(d Descriptor) ([]byte, error) {
	if err := ValidateDescriptor(d); err != nil {
		return nil, err
	}

	var b strings.Builder
	writeTOMLIntKV(&b, "format", d.Format)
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

	if d.Media != nil {
		for _, slot := range d.Media.Slots {
			b.WriteString("\n[[media.slots]]\n")
			writeTOMLStringKV(&b, "id", slot.ID)
			writeTOMLStringKV(&b, "kind", slot.Kind)
			writeTOMLStringKV(&b, "transport", slot.Transport)
			writeTOMLIntKV(&b, "target_index", slot.TargetIndex)
			writeTOMLBoolKV(&b, "required", slot.Required)
			writeTOMLBoolKV(&b, "hot_swap", slot.HotSwap)
			writeTOMLBoolKV(&b, "writable", slot.Writable)
			if len(slot.Extensions) > 0 {
				writeTOMLStringArrayKV(&b, "extensions", slot.Extensions)
			}
			writeTOMLIntKV(&b, "min_bytes", slot.MinBytes)
			writeTOMLIntKV(&b, "max_bytes", slot.MaxBytes)
			if slot.Format != "" {
				writeTOMLStringKV(&b, "format", slot.Format)
			}
			if slot.Icon != "" {
				writeTOMLStringKV(&b, "icon", slot.Icon)
			}
		}
	}

	if d.Firmware != nil {
		for _, slot := range d.Firmware.Slots {
			b.WriteString("\n[[firmware.slots]]\n")
			writeTOMLStringKV(&b, "id", slot.ID)
			writeTOMLBoolKV(&b, "required", slot.Required)
			writeTOMLStringKV(&b, "delivery", slot.Delivery)
			if len(slot.WhenExtensions) > 0 {
				writeTOMLStringArrayKV(&b, "when_extensions", slot.WhenExtensions)
			}
			if slot.RegionKeyed {
				writeTOMLBoolKV(&b, "region_keyed", slot.RegionKeyed)
			}
			for _, file := range slot.Files {
				b.WriteString("\n[[firmware.slots.files]]\n")
				writeTOMLStringKV(&b, "role", file.Role)
				writeTOMLIntKV(&b, "target_index", file.TargetIndex)
				if len(file.Candidates) > 0 {
					writeTOMLStringArrayKV(&b, "candidates", file.Candidates)
				}
				writeTOMLIntArrayKV(&b, "sizes", file.Sizes)
			}
		}
	}

	writeCPUTOML(&b, d.CPU)

	encoded := []byte(b.String())
	if len(encoded) > MaxManifestSize {
		return nil, fmt.Errorf("core package: encoded manifest exceeds %d bytes", MaxManifestSize)
	}
	return encoded, nil
}

// BuildFormat2Archive validates descriptor and payload bytes, constructs a
// canonical restricted ustar .fcore archive, and verifies it via PrepareImport.
func BuildFormat2Archive(d Descriptor, payload []byte) ([]byte, Inspection, error) {
	return buildTwoMemberArchive(d, payload, EncodeFormat2Manifest)
}

// BuildFormat6Archive validates a format-6 descriptor and payload bytes,
// constructs a canonical restricted ustar .fcore archive, and verifies it via
// PrepareImport.
func BuildFormat6Archive(d Descriptor, payload []byte) ([]byte, Inspection, error) {
	return buildTwoMemberArchive(d, payload, EncodeFormat6Manifest)
}

func buildTwoMemberArchive(d Descriptor, payload []byte, encode func(Descriptor) ([]byte, error)) ([]byte, Inspection, error) {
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
	manifest, err := encode(d)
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
