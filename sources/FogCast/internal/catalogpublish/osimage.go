package catalogpublish

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fes-system/fes/sources/software/appliance"
	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/ext4image"
)

const (
	softwareBasePath    = "/etc/fes/software-base.json"
	maxSoftwareBaseSize = 64 << 10
	fdtMagic            = 0xd00dfeed
)

// LinuxImageDescriptor describes an appliance release directory (release.json
// and rootfs.img, as `make release` writes it). It checks the image against its
// manifest and reads the image's software base record from the ext4 image.
// The payload URL is left for the publisher to fill in.
func LinuxImageDescriptor(releaseDir string) (corecatalog.OSImageDescriptor, error) {
	raw, err := readRegularBounded(filepath.Join(releaseDir, "release.json"), appliance.MaxManifestSize)
	if err != nil {
		return corecatalog.OSImageDescriptor{}, err
	}
	var head struct {
		Board string `json:"board"`
	}
	if err := json.Unmarshal(raw, &head); err != nil {
		return corecatalog.OSImageDescriptor{}, fmt.Errorf("release.json: %w", err)
	}
	m, _, err := appliance.DecodeManifestForBoard(bytes.NewReader(raw), head.Board)
	if err == nil {
		err = m.ValidateForBoard(head.Board)
	}
	if err != nil {
		return corecatalog.OSImageDescriptor{}, fmt.Errorf("release.json: %w", err)
	}
	imagePath := filepath.Join(releaseDir, "rootfs.img")
	sha, size, err := hashFile(imagePath, appliance.MaxImageSize)
	if err != nil {
		return corecatalog.OSImageDescriptor{}, err
	}
	if sha != m.ImageSHA256 || size != m.ImageSize {
		return corecatalog.OSImageDescriptor{}, errors.New("rootfs.img is not the image release.json names")
	}
	f, err := os.Open(imagePath)
	if err != nil {
		return corecatalog.OSImageDescriptor{}, err
	}
	defer f.Close()
	baseRaw, err := ext4image.ReadFile(f, softwareBasePath, maxSoftwareBaseSize)
	if err != nil {
		return corecatalog.OSImageDescriptor{}, fmt.Errorf("rootfs.img %s: %w", softwareBasePath, err)
	}
	var base corecatalog.SoftwareBase
	dec := json.NewDecoder(bytes.NewReader(baseRaw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&base); err != nil {
		return corecatalog.OSImageDescriptor{}, fmt.Errorf("rootfs.img %s: %w", softwareBasePath, err)
	}
	d := corecatalog.OSImageDescriptor{
		Format:        corecatalog.OSImageDescriptorFormat,
		FormatVersion: fmt.Sprintf("%d.%d", corecatalog.OSImageDescriptorMajor, corecatalog.OSImageDescriptorMinor),
		Platform:      corecatalog.OSImagePlatform(m.Board, corecatalog.OSLinux),
		Board:         m.Board,
		OS:            corecatalog.OSLinux,
		Version:       m.Version,
		FESRevision:   m.FESRevision,
		Payload:       corecatalog.OSImagePayload{Kind: corecatalog.PayloadApplianceRootfs, SHA256: sha, Size: size},
		Requires:      corecatalog.OSImageRequires{BootstrapABI: m.BootABI, KernelSHA256: m.KernelSHA256},
		Linux:         &corecatalog.LinuxImage{ReleaseManifest: json.RawMessage(bytes.TrimSpace(raw)), SoftwareBase: base},
	}
	return d, validateUnpublished(d)
}

// TamaGoImageDescriptor describes a DE25 TamaGo dual-boot FIT (the file
// installed as FES/UPLOAD.BIN). The FIT carries no release record of its own,
// so the caller names the version and the FES commit it was built from.
func TamaGoImageDescriptor(fitPath, version, fesRevision string) (corecatalog.OSImageDescriptor, error) {
	data, err := readRegularBounded(fitPath, corecatalog.MaxDualBootFITSize)
	if err != nil {
		return corecatalog.OSImageDescriptor{}, err
	}
	if len(data) < 40 || binary.BigEndian.Uint32(data[0:4]) != fdtMagic || int(binary.BigEndian.Uint32(data[4:8])) > len(data) {
		return corecatalog.OSImageDescriptor{}, errors.New("dual-boot FIT has no valid FDT header")
	}
	sha, size, err := hashFile(fitPath, corecatalog.MaxDualBootFITSize)
	if err != nil {
		return corecatalog.OSImageDescriptor{}, err
	}
	d := corecatalog.OSImageDescriptor{
		Format:        corecatalog.OSImageDescriptorFormat,
		FormatVersion: fmt.Sprintf("%d.%d", corecatalog.OSImageDescriptorMajor, corecatalog.OSImageDescriptorMinor),
		Platform:      corecatalog.OSImagePlatform(appliance.BoardDE25, corecatalog.OSTamaGo),
		Board:         appliance.BoardDE25,
		OS:            corecatalog.OSTamaGo,
		Version:       strings.TrimSpace(version),
		FESRevision:   strings.TrimSpace(fesRevision),
		Payload:       corecatalog.OSImagePayload{Kind: corecatalog.PayloadDualBootFIT, SHA256: sha, Size: size},
		Requires:      corecatalog.OSImageRequires{DualBootABI: corecatalog.DualBootABIV1},
	}
	return d, validateUnpublished(d)
}

// validateUnpublished runs the descriptor checks before the publisher has a
// blob URL for the payload.
func validateUnpublished(d corecatalog.OSImageDescriptor) error {
	d.Payload.URL = "blobs/pending"
	return d.Validate()
}
