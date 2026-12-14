package catalog

import (
	"fmt"
	"strings"

	"github.com/fes-system/fes/sources/software/internal/systems"
	"github.com/fes-system/fes/sources/software/protocol"
)

// Platform is a host-owned browse/scan identity. It is not a host/target
// protocol system unless LaunchSystem is set.
type Platform struct {
	ID           protocol.System
	Label        string
	Extensions   map[string]struct{}
	LaunchSystem protocol.System
	Tags         []string
}

type PlatformRegistry struct {
	byID map[protocol.System]Platform
}

// CorePlatform is the browse-only catalog grouping for installed FPGA core
// packages. Package activation is resolved by the host and has no cartridge
// protocol system mapping.
const CorePlatform protocol.System = "fpga"

func DefaultPlatforms() PlatformRegistry {
	rows := systems.Rows()
	platforms := make([]Platform, 0, len(rows)+1)
	for _, row := range rows {
		platform := Platform{ID: row.PlatformID, Label: row.Label, Extensions: platformExtensions(row.Extensions...)}
		platform.LaunchSystem = row.LaunchSystem
		platform.Tags = append([]string(nil), row.Tags...)
		platforms = append(platforms, platform)
	}
	platforms = append(platforms, Platform{ID: CorePlatform, Label: "FPGA cores", Extensions: platformExtensions()})
	return NewPlatformRegistry(platforms...)
}

func NewPlatformRegistry(platforms ...Platform) PlatformRegistry {
	result := PlatformRegistry{byID: make(map[protocol.System]Platform, len(platforms))}
	for _, platform := range platforms {
		result.byID[platform.ID] = clonePlatform(platform)
	}
	return result
}

func (r PlatformRegistry) Lookup(id protocol.System) (Platform, bool) {
	platform, ok := r.byID[id]
	return clonePlatform(platform), ok
}

func (r PlatformRegistry) LookupID(id string) (Platform, bool) {
	return r.Lookup(protocol.System(id))
}

func ValidatePlatform(id protocol.System) error {
	if _, ok := DefaultPlatforms().Lookup(id); !ok {
		return fmt.Errorf("unsupported catalog platform %q", id)
	}
	return nil
}

// Launchable reports whether the platform maps to a public protocol launch
// system. The service independently admits described FPGA packages.
func Launchable(id protocol.System) bool {
	platform, ok := DefaultPlatforms().Lookup(id)
	if !ok {
		return false
	}
	if platform.LaunchSystem == "" {
		return false
	}
	return protocol.ValidateSystem(platform.LaunchSystem) == nil
}

func PlatformLabel(id protocol.System) string {
	if platform, ok := DefaultPlatforms().Lookup(id); ok {
		return platform.Label
	}
	return strings.TrimSpace(string(id))
}

// PlatformTags are the hardware classification tags for a platform.
func PlatformTags(id protocol.System) []string {
	if platform, ok := DefaultPlatforms().Lookup(id); ok && len(platform.Tags) > 0 {
		return platform.Tags
	}
	return nil
}

func clonePlatform(platform Platform) Platform {
	copy := platform
	copy.Extensions = make(map[string]struct{}, len(platform.Extensions))
	for extension := range platform.Extensions {
		copy.Extensions[extension] = struct{}{}
	}
	copy.Tags = append([]string(nil), platform.Tags...)
	return copy
}

func platformExtensions(values ...string) map[string]struct{} {
	result := make(map[string]struct{}, len(values))
	for _, value := range values {
		result[value] = struct{}{}
	}
	return result
}
