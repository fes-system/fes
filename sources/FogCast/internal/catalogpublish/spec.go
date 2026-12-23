package catalogpublish

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path/filepath"
	"strings"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/pelletier/go-toml/v2"
)

// Spec is the declarative input manifest consumed by Publish.
type Spec struct {
	PublisherID string         `toml:"publisher_id" json:"publisher_id"`
	Channel     string         `toml:"channel" json:"channel"`
	PublishedAt string         `toml:"published_at" json:"published_at,omitempty"`
	Cores       []CoreSpec     `toml:"cores" json:"cores,omitempty"`
	Rooms       []RoomSpec     `toml:"rooms" json:"rooms,omitempty"`
	Themes      []ThemeSpec    `toml:"themes" json:"themes,omitempty"`
	KitSoftware []SoftwareSpec `toml:"kit_software" json:"kit_software,omitempty"`
	OSImages    []OSImageSpec  `toml:"os_images" json:"os_images,omitempty"`
	Firmware    []FirmwareSpec `toml:"firmware" json:"firmware,omitempty"`
	// StarterGames name staged starter game object directories.
	StarterGames []StarterGameSpec `toml:"starter_games" json:"starter_games,omitempty"`
}

// ContractSpec describes an ABI or required interface entry in a Spec.
type ContractSpec struct {
	ID    string `toml:"id" json:"id"`
	Major int64  `toml:"major" json:"major"`
	Minor int64  `toml:"minor" json:"minor"`
}

// CompatibilitySpec holds board, profile, and interface requirements for a core.
type CompatibilitySpec struct {
	Platform           string         `toml:"platform" json:"platform"`
	ProgrammingProfile string         `toml:"programming_profile" json:"programming_profile"`
	ABI                *ContractSpec  `toml:"abi" json:"abi,omitempty"`
	RequiredInterfaces []ContractSpec `toml:"required_interfaces" json:"required_interfaces,omitempty"`
}

// MediaProfileSpec describes ROM/media expectations for a published core.
type MediaProfileSpec struct {
	Extensions       []string `toml:"extensions" json:"extensions,omitempty"`
	RequiresMedia    bool     `toml:"requires_media" json:"requires_media"`
	SystemMenuLabel  string   `toml:"system_menu_label" json:"system_menu_label,omitempty"`
	SupportsSaves    bool     `toml:"supports_saves" json:"supports_saves"`
	FirmwareRequired []string `toml:"firmware_required" json:"firmware_required,omitempty"`
	FirmwareFile     string   `toml:"firmware_file" json:"firmware_file,omitempty"`
	SuggestedFolders []string `toml:"suggested_folders" json:"suggested_folders,omitempty"`
}

// VideoPartSpec pairs a profile name ("direct" or "scanlines") with a local .tar asset.
type VideoPartSpec struct {
	Profile string `toml:"profile" json:"profile"`
	Archive string `toml:"archive" json:"archive"`
}

// CoreSpec describes either a first-party .fcore package or an upstream MiSTer RBF recipe.
type CoreSpec struct {
	CoreID        string                      `toml:"core_id" json:"core_id,omitempty"`
	System        string                      `toml:"system" json:"system,omitempty"`
	FamilyID      string                      `toml:"family_id" json:"family_id,omitempty"`
	Label         string                      `toml:"label" json:"label,omitempty"`
	Description   string                      `toml:"description" json:"description,omitempty"`
	CoreClass     string                      `toml:"core_class" json:"core_class"`
	SystemGroup   string                      `toml:"system_group" json:"system_group,omitempty"`
	Origin        string                      `toml:"origin" json:"origin,omitempty"`
	Standing      string                      `toml:"standing" json:"standing"`
	ReleaseScope  string                      `toml:"release_scope" json:"release_scope,omitempty"`
	Version       string                      `toml:"version" json:"version,omitempty"`
	License       string                      `toml:"license" json:"license"`
	Homepage      string                      `toml:"homepage" json:"homepage,omitempty"`
	ReleaseNotes  string                      `toml:"release_notes" json:"release_notes,omitempty"`
	Icon          string                      `toml:"icon" json:"icon,omitempty"`
	Compatibility CompatibilitySpec           `toml:"compatibility" json:"compatibility"`
	MediaProfile  MediaProfileSpec            `toml:"media_profile" json:"media_profile"`
	Presentation  *corecatalog.PresentationV2 `toml:"presentation" json:"presentation,omitempty"`
	Source        *corecatalog.SourceV2       `toml:"source" json:"source,omitempty"`
	Credits       []string                    `toml:"credits" json:"credits,omitempty"`

	Kind        string          `toml:"kind" json:"kind,omitempty"`
	Archive     string          `toml:"archive" json:"archive,omitempty"`
	OptionsFile string          `toml:"options_file" json:"options_file,omitempty"`
	VideoParts  []VideoPartSpec `toml:"video_parts" json:"video_parts,omitempty"`

	UpstreamURL     string   `toml:"upstream_url" json:"upstream_url,omitempty"`
	MirrorURLs      []string `toml:"mirror_urls" json:"mirror_urls,omitempty"`
	RBFFile         string   `toml:"rbf_file" json:"rbf_file,omitempty"`
	RBFSHA256       string   `toml:"rbf_sha256" json:"rbf_sha256,omitempty"`
	RBFSize         int64    `toml:"rbf_size" json:"rbf_size,omitempty"`
	TargetDevice    string   `toml:"target_device" json:"target_device,omitempty"`
	BuildRepository string   `toml:"build_repository" json:"build_repository,omitempty"`
	BuildRevision   string   `toml:"build_revision" json:"build_revision,omitempty"`
	Toolchain       string   `toml:"toolchain" json:"toolchain,omitempty"`
}

// RoomSpec describes a downloadable Lua room pack (.zip or directory).
type RoomSpec struct {
	ID            string   `toml:"id" json:"id,omitempty"`
	Title         string   `toml:"title" json:"title,omitempty"`
	Author        string   `toml:"author" json:"author,omitempty"`
	Version       string   `toml:"version" json:"version"`
	MinUIAPI      int64    `toml:"min_ui_api" json:"min_ui_api,omitempty"`
	Description   string   `toml:"description" json:"description,omitempty"`
	PreviewImages []string `toml:"preview_images" json:"preview_images,omitempty"`
	Archive       string   `toml:"archive" json:"archive,omitempty"`
	Dir           string   `toml:"dir" json:"dir,omitempty"`
}

// ThemeSpec describes a downloadable .toml or .json theme pack.
type ThemeSpec struct {
	ID            string   `toml:"id" json:"id"`
	Title         string   `toml:"title" json:"title,omitempty"`
	Author        string   `toml:"author" json:"author"`
	Version       string   `toml:"version" json:"version"`
	MinUIAPI      int64    `toml:"min_ui_api" json:"min_ui_api,omitempty"`
	Description   string   `toml:"description" json:"description,omitempty"`
	PreviewImages []string `toml:"preview_images" json:"preview_images,omitempty"`
	File          string   `toml:"file" json:"file"`
}

// SoftwareSpec describes a signed kit-software .tar release bundle.
type SoftwareSpec struct {
	ID            string   `toml:"id" json:"id,omitempty"`
	Version       string   `toml:"version" json:"version,omitempty"`
	Platform      string   `toml:"platform" json:"platform,omitempty"`
	PublishedAt   string   `toml:"published_at" json:"published_at,omitempty"`
	ReleaseNotes  string   `toml:"release_notes" json:"release_notes,omitempty"`
	AddedProfiles []string `toml:"added_profiles" json:"added_profiles,omitempty"`
	Bundle        string   `toml:"bundle" json:"bundle"`
}

// OSImageSpec describes an OS image (ADR 0012): its fes.os-image descriptor
// and the payload file the descriptor names. The publisher stages the payload,
// writes its blob URL into the descriptor and lists the descriptor blob.
type OSImageSpec struct {
	ID           string `toml:"id" json:"id"`
	PublishedAt  string `toml:"published_at" json:"published_at,omitempty"`
	ReleaseNotes string `toml:"release_notes" json:"release_notes,omitempty"`
	Descriptor   string `toml:"descriptor" json:"descriptor"`
	Payload      string `toml:"payload" json:"payload"`
}

// FirmwareSpec names one staged bundled-firmware object directory (ADR
// 0014), as scripts/bundled_firmware.py writes it. The publisher checks it
// as a kit would, packs it as one archive blob and lists it.
type FirmwareSpec struct {
	Dir string `toml:"dir" json:"dir"`
}

// StarterGameSpec names one staged starter game object directory
// (internal/startergame). The publisher checks it as a kit would, packs it
// as one archive blob and lists it.
type StarterGameSpec struct {
	Dir string `toml:"dir" json:"dir"`
}

// LoadSpec decodes a publisher .toml or .json spec, rejecting unknown fields.
func LoadSpec(path string) (Spec, error) {
	data, err := readBoundedFile(strings.TrimSpace(path), corecatalog.MaxIndexV2Size)
	if err != nil {
		return Spec{}, err
	}
	ext := strings.ToLower(filepath.Ext(path))
	var spec Spec
	switch ext {
	case ".toml":
		dec := toml.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&spec); err != nil {
			return Spec{}, fmt.Errorf("catalogpublish: decode toml spec: %w", err)
		}
	case ".json":
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&spec); err != nil {
			return Spec{}, fmt.Errorf("catalogpublish: decode json spec: %w", err)
		}
		var extra any
		if dec.Decode(&extra) != io.EOF {
			return Spec{}, errors.New("catalogpublish: unexpected trailing json spec data")
		}
	default:
		return Spec{}, fmt.Errorf("catalogpublish: unsupported spec extension %q (expected .toml or .json)", ext)
	}
	return spec, nil
}
