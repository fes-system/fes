package corecatalog

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/fes-system/fes/sources/software/appliance"
)

// An os_images entry names a small descriptor blob, not the image itself
// (ADR 0012). The descriptor carries everything a kit needs to decide whether
// it can run the image, and points at the payload. Keeping these fields out of
// the index means kits that decode the index strictly keep accepting it.
const (
	OSImageDescriptorFormat = "fes.os-image"
	// OSImageDescriptorMajor and OSImageDescriptorMinor are the descriptor
	// format this reader knows. A higher minor of the same major may add
	// optional fields, which the reader ignores. Another major is refused.
	OSImageDescriptorMajor = 1
	OSImageDescriptorMinor = 0
	MaxOSImageDescriptor   = 64 << 10

	OSLinux  = "linux"
	OSTamaGo = "tamago"

	// PayloadApplianceRootfs is a raw ext4 appliance release image, staged
	// through the agent's /v1/update routes.
	PayloadApplianceRootfs = "appliance-rootfs"
	// PayloadDualBootFIT is a TamaGo dual-boot FIT, installed as FES/UPLOAD.BIN.
	PayloadDualBootFIT = "dualboot-fit"

	// DualBootABIV1 is FES_DUALBOOT_ABI_VERSION 1 in
	// platform/embedded/dualboot/dualboot_abi.h.
	DualBootABIV1 = "fes-dualboot-v1"

	// MaxDualBootFITSize matches storagepolicy.MaxDualBootUploadBytes.
	MaxDualBootFITSize int64 = 16 << 20
)

// ErrOSImageFormat reports a descriptor in a format major this reader does not
// know. A kit passes over such an entry rather than treating it as an error.
var ErrOSImageFormat = errors.New("unsupported os image descriptor format")

var formatVersionRE = regexp.MustCompile(`^(0|[1-9][0-9]{0,8})\.(0|[1-9][0-9]{0,8})$`)

// OSImageDescriptor is the JSON document an os_images entry points at.
type OSImageDescriptor struct {
	Format        string `json:"format"`
	FormatVersion string `json:"format_version"`
	// Platform is the index entry's platform: Board and OS joined by a dot.
	Platform    string          `json:"platform"`
	Board       string          `json:"board"`
	OS          string          `json:"os"`
	Version     string          `json:"version"`
	FESRevision string          `json:"fes_revision"`
	Payload     OSImagePayload  `json:"payload"`
	Requires    OSImageRequires `json:"requires"`
	Linux       *LinuxImage     `json:"linux,omitempty"`
}

// OSImagePayload is the image itself. URL resolves like every other blob URL:
// relative to the index, or an absolute HTTPS URL.
type OSImagePayload struct {
	Kind   string `json:"kind"`
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

// OSImageRequires names what must already be on the card. A channel update
// never changes these, so a kit with different ones passes over the image.
type OSImageRequires struct {
	// Linux: the stable bootstrap ABI and the kernel it boots.
	BootstrapABI string `json:"bootstrap_abi,omitempty"`
	KernelSHA256 string `json:"kernel_sha256,omitempty"`
	// TamaGo: the selector U-Boot's dual-boot ABI.
	DualBootABI string `json:"dualboot_abi,omitempty"`
}

// LinuxImage carries the release's own records, so a kit can stage the image
// and check software-before-image without downloading the image first.
type LinuxImage struct {
	// ReleaseManifest is release.json exactly as the release directory holds
	// it. The agent's stage route takes these bytes as the manifest header.
	ReleaseManifest json.RawMessage `json:"release_manifest"`
	// SoftwareBase is the image's /etc/fes/software-base.json.
	SoftwareBase SoftwareBase `json:"software_base"`
}

// SoftwareBase mirrors appliance/software.Compatibility, the record a Linux
// image's supervisor enforces on kit software. It is repeated here so the
// catalog reader stays free of the Linux-only software store.
type SoftwareBase struct {
	Board        string            `json:"board"`
	Architecture string            `json:"architecture"`
	BaseContract string            `json:"base_contract"`
	Interfaces   map[string]string `json:"interfaces"`
	Requires     map[string]string `json:"requires,omitempty"`
}

// OSImagePlatform joins a board and an OS into an os_images platform.
func OSImagePlatform(board, osName string) string { return board + "." + osName }

// DecodeOSImageDescriptor strictly decodes and validates a descriptor. Fields
// unknown to this reader are refused unless the descriptor declares a higher
// minor of the same major. A different major returns ErrOSImageFormat.
func DecodeOSImageDescriptor(data []byte) (OSImageDescriptor, error) {
	if len(data) == 0 || len(data) > MaxOSImageDescriptor || !utf8.Valid(data) {
		return OSImageDescriptor{}, errors.New("os image descriptor must be bounded valid UTF-8")
	}
	var head struct {
		Format        string `json:"format"`
		FormatVersion string `json:"format_version"`
	}
	if err := json.Unmarshal(data, &head); err != nil {
		return OSImageDescriptor{}, fmt.Errorf("os image descriptor: %w", err)
	}
	if head.Format != OSImageDescriptorFormat {
		return OSImageDescriptor{}, fmt.Errorf("%w: format %q", ErrOSImageFormat, head.Format)
	}
	major, minor, err := parseFormatVersion(head.FormatVersion)
	if err != nil {
		return OSImageDescriptor{}, err
	}
	if major != OSImageDescriptorMajor {
		return OSImageDescriptor{}, fmt.Errorf("%w: version %s", ErrOSImageFormat, head.FormatVersion)
	}
	d := json.NewDecoder(bytes.NewReader(data))
	if minor <= OSImageDescriptorMinor {
		d.DisallowUnknownFields()
	}
	var desc OSImageDescriptor
	if err := d.Decode(&desc); err != nil {
		return OSImageDescriptor{}, fmt.Errorf("os image descriptor: %w", err)
	}
	var extra any
	if d.Decode(&extra) != io.EOF {
		return OSImageDescriptor{}, errors.New("os image descriptor: trailing data")
	}
	if err := desc.Validate(); err != nil {
		return OSImageDescriptor{}, err
	}
	return desc, nil
}

func parseFormatVersion(v string) (int, int, error) {
	m := formatVersionRE.FindStringSubmatch(v)
	if m == nil {
		return 0, 0, fmt.Errorf("os image descriptor: invalid format_version %q", v)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	return major, minor, nil
}

// Validate checks the descriptor's own consistency. For Linux it also binds
// the release manifest to the payload, board, bootstrap and kernel.
func (d OSImageDescriptor) Validate() error {
	if d.Format != OSImageDescriptorFormat {
		return fmt.Errorf("%w: format %q", ErrOSImageFormat, d.Format)
	}
	if _, _, err := parseFormatVersion(d.FormatVersion); err != nil {
		return err
	}
	if !identRE.MatchString(d.Board) || strings.Contains(d.Board, ".") {
		return errors.New("os image descriptor: invalid board")
	}
	if d.Platform != OSImagePlatform(d.Board, d.OS) {
		return errors.New("os image descriptor: platform must be board.os")
	}
	if err := cleanText(d.Version, true, 128, false); err != nil {
		return fmt.Errorf("os image descriptor: version: %w", err)
	}
	if strings.TrimSpace(d.Version) != d.Version {
		return errors.New("os image descriptor: version has surrounding space")
	}
	if !hex40Lower(d.FESRevision) {
		return errors.New("os image descriptor: fes_revision must be a full lowercase Git SHA-1")
	}
	if !validCatalogURL(d.Payload.URL, true) || !digest.MatchString(d.Payload.SHA256) || d.Payload.Size < 1 {
		return errors.New("os image descriptor: invalid payload")
	}
	switch d.OS {
	case OSLinux:
		return d.validateLinux()
	case OSTamaGo:
		return d.validateTamaGo()
	default:
		return fmt.Errorf("os image descriptor: unknown os %q", d.OS)
	}
}

func (d OSImageDescriptor) validateLinux() error {
	if d.Payload.Kind != PayloadApplianceRootfs {
		return errors.New("os image descriptor: linux payload must be appliance-rootfs")
	}
	if d.Requires.DualBootABI != "" || d.Requires.BootstrapABI != appliance.BootABI || !digest.MatchString(d.Requires.KernelSHA256) {
		return errors.New("os image descriptor: linux requires bootstrap_abi and kernel_sha256 only")
	}
	if d.Linux == nil {
		return errors.New("os image descriptor: linux record missing")
	}
	m, err := d.ReleaseManifest()
	if err != nil {
		return err
	}
	if m.ImageSHA256 != d.Payload.SHA256 || m.ImageSize != d.Payload.Size {
		return errors.New("os image descriptor: release manifest does not name the payload")
	}
	if m.KernelSHA256 != d.Requires.KernelSHA256 || m.BootABI != d.Requires.BootstrapABI {
		return errors.New("os image descriptor: release manifest differs from requires")
	}
	if m.Version != d.Version || m.FESRevision != d.FESRevision {
		return errors.New("os image descriptor: release manifest differs in version or fes_revision")
	}
	base := d.Linux.SoftwareBase
	if base.Board != d.Board || base.Architecture == "" || base.BaseContract == "" || len(base.Interfaces) == 0 {
		return errors.New("os image descriptor: invalid software_base")
	}
	return nil
}

func (d OSImageDescriptor) validateTamaGo() error {
	if d.Payload.Kind != PayloadDualBootFIT {
		return errors.New("os image descriptor: tamago payload must be dualboot-fit")
	}
	if d.Payload.Size > MaxDualBootFITSize {
		return errors.New("os image descriptor: dual-boot FIT exceeds 16 MiB")
	}
	if d.Requires.BootstrapABI != "" || d.Requires.KernelSHA256 != "" || d.Requires.DualBootABI != DualBootABIV1 {
		return errors.New("os image descriptor: tamago requires dualboot_abi only")
	}
	if d.Linux != nil {
		return errors.New("os image descriptor: tamago image has a linux record")
	}
	return nil
}

// ReleaseManifest decodes the Linux release manifest for the descriptor's board.
func (d OSImageDescriptor) ReleaseManifest() (appliance.Manifest, error) {
	if d.Linux == nil {
		return appliance.Manifest{}, errors.New("os image descriptor: not a linux image")
	}
	m, _, err := appliance.DecodeManifestForBoard(bytes.NewReader(d.Linux.ReleaseManifest), d.Board)
	if err != nil {
		return appliance.Manifest{}, fmt.Errorf("os image descriptor: release manifest: %w", err)
	}
	if err := m.ValidateForBoard(d.Board); err != nil {
		return appliance.Manifest{}, fmt.Errorf("os image descriptor: release manifest: %w", err)
	}
	return m, nil
}

// MatchesEntry checks that a descriptor is the one its index entry describes.
func (d OSImageDescriptor) MatchesEntry(e OSImageV2) error {
	if d.Platform != e.Platform || d.Version != e.Version {
		return errors.New("os image descriptor does not match its index entry")
	}
	return nil
}

func hex40Lower(s string) bool {
	return hex40RE.MatchString(s) && strings.ToLower(s) == s
}
