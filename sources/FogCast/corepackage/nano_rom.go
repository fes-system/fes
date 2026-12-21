package corepackage

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// Nano format 3 retains one firmware image that is delivered beside the
// unchanged payload: to the CPU-fed held-ROM endpoint, or at launch over the
// fes.computer mailbox. This map names no physical address, bridge grant or
// bitstream destinations.
const maxNanoROMMapBytes = 1024

func nanoROM(d Descriptor) bool {
	return d.Format == 3 && d.Target.Platform == "de25_nano" && d.Target.Device == "A5EB013BB23BE4SCS"
}

// nanoROMEncoding is the map encoding fixed by the package's one required ROM
// transport interface. Declaring both, neither, or one that is optional or at
// another version has no encoding.
func nanoROMEncoding(d Descriptor) (string, bool) {
	encoding, transports := "", 0
	for _, i := range d.Interfaces {
		selected := ""
		switch i.ID {
		case "fes.embedded.rom":
			selected = "cpu-csr-v1"
		case "fes.fabric.firmware-upload":
			selected = "gp-firmware-upload-v1"
		default:
			continue
		}
		transports++
		if i.Major == 1 && i.Minor == 0 && i.Required {
			encoding = selected
		}
	}
	return encoding, transports == 1 && encoding != ""
}

// MaxROMSourceSize bounds a ROM a linker writes into the bitstream's memory
// blocks. MaxUploadedFirmwareSize bounds one the runtime uploads instead: it
// is fes.fabric.firmware-upload's FesFirmwareUploadMaxBytes
// (sources/mister-packages/packages/fabric/fes_fabric_firmware_upload.yaml),
// which the mailbox endpoint and both runtimes already enforce.
const (
	MaxROMSourceSize        = 256 << 10
	MaxUploadedFirmwareSize = 1 << 20
)

// maxROMSource is the largest ROM source the package may declare.
func maxROMSource(d Descriptor) int64 {
	if FirmwareUpload(d) {
		return MaxUploadedFirmwareSize
	}
	return MaxROMSourceSize
}

// FirmwareUpload reports a Nano package whose one firmware image the runtime
// uploads over the fes.computer mailbox at launch. Its payload is programmed
// unchanged, so no linker runs and the ROM source itself goes to the kit.
func FirmwareUpload(d Descriptor) bool {
	encoding, ok := nanoROMEncoding(d)
	return nanoROM(d) && d.ROM != nil && ok && encoding == "gp-firmware-upload-v1"
}

// firmwareUploadMachine admits a DE25 computer package the runtime launches
// this way: a fes.computer 1.x this host supports (a minor bump is
// compatible) and the firmware size the sealed package declares, which its
// producer built the endpoint for. ROM input already requires the image to
// be exactly that size.
func firmwareUploadMachine(d Descriptor) error {
	if !FirmwareUpload(d) || d.Target.ProgrammingProfile != "de25-linux-computer-v1" || !SupportedComputerABI(d.ABI) {
		return errors.New("firmware upload requires a DE25 fes.computer package this host supports")
	}
	return nil
}

func validateNanoROMMap(ctx context.Context, r io.Reader, size int64, d Descriptor) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if !nanoROM(d) || d.ROM == nil || size < 1 || size > maxNanoROMMapBytes {
		return errors.New("invalid held-ROM map scope or bound")
	}
	raw, err := io.ReadAll(io.LimitReader(r, size+1))
	if err != nil {
		return err
	}
	if int64(len(raw)) != size || !utf8.Valid(raw) {
		return errors.New("invalid held-ROM map length or UTF-8")
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	token, err := decoder.Token()
	if err != nil || token != json.Delim('{') {
		return errors.New("held-ROM map requires an object")
	}
	seen := make(map[string]bool)
	var format, sourceSize int64
	var device, encoding, base string
	for decoder.More() {
		token, err = decoder.Token()
		key, ok := token.(string)
		if err != nil || !ok || seen[key] {
			return errors.New("invalid or duplicate held-ROM map key")
		}
		seen[key] = true
		switch key {
		case "format":
			err = decoder.Decode(&format)
		case "device":
			err = decoder.Decode(&device)
		case "encoding":
			err = decoder.Decode(&encoding)
		case "base_sha256":
			err = decoder.Decode(&base)
		case "source_size":
			err = decoder.Decode(&sourceSize)
		default:
			return errors.New("unknown held-ROM map key")
		}
		if err != nil {
			return err
		}
	}
	token, err = decoder.Token()
	if err != nil || token != json.Delim('}') {
		return errors.New("incomplete held-ROM map")
	}
	var extra any
	expected, ok := nanoROMEncoding(d)
	if decoder.Decode(&extra) != io.EOF || len(seen) != 5 || format != 1 || !ok ||
		device != d.Target.Device || encoding != expected ||
		base != d.Payload.SHA256 || sourceSize != d.ROM.SourceSize {
		return errors.New("held-ROM map differs from sealed package")
	}
	return ctx.Err()
}
