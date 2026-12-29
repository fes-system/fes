package misterruntime

import (
	"context"
	"reflect"

	"github.com/fes-system/fes/sources/fpga/expansion"
	"github.com/fes-system/fes/sources/software/corepackage"
)

type PartPath struct {
	Role string `json:"role"`
	Path string `json:"path"`
}

func validPartsComposition(c expansion.PartsComposition, id string) bool {
	calculated, err := expansion.PartsCompositionID(c.PackageID, c.Layout, c.Parts, c.PayloadSHA256)
	if err != nil || calculated != c.ID || c.PackageID != id || !protocol2Hex64.MatchString(c.ShellSHA256) || c.PayloadSize < 40408 || c.PayloadSize > corepackage.MaxPayloadSize {
		return false
	}
	for i, p := range c.Parts {
		if i > 0 && c.Parts[i-1].Role >= p.Role {
			return false
		}
	}
	return true
}

func partPaths(s corepackage.Staged) []PartPath {
	result := make([]PartPath, len(s.PartDirectories))
	for i, p := range s.PartDirectories {
		result[i] = PartPath{p.Role, p.Directory}
	}
	return result
}

func clonePartsComposition(c *expansion.PartsComposition) *expansion.PartsComposition {
	if c == nil {
		return nil
	}
	copy := *c
	copy.Parts = append([]expansion.PartSelection(nil), c.Parts...)
	return &copy
}

// ROM parts reuse the existing composed-ROM operation and its separate source
// receipt; the parts tuple describes the retained pre-ROM overlay.
type protocol2ROMPartsCompositionControl interface {
	LoadROMPartsComposedCore(context.Context, string, string, []PartPath, string, expansion.PartsComposition, string, corepackage.ROMLinkIdentity) (Protocol2Response, error)
}

func (client *Client) LoadROMPartsComposedCore(ctx context.Context, path, id string, parts []PartPath, payload string, c expansion.PartsComposition, programmed string, link corepackage.ROMLinkIdentity) (Protocol2Response, error) {
	return client.LoadROMPartsComposedCoreWithInitialMedia(ctx, path, id, parts, payload, c, programmed, link, nil)
}
func (client *Client) LoadROMPartsComposedCoreWithInitialMedia(ctx context.Context, path, id string, parts []PartPath, payload string, c expansion.PartsComposition, programmed string, link corepackage.ROMLinkIdentity, initial *InitialMediaRequest) (Protocol2Response, error) {
	if !validInitialMediaRequest(initial) {
		return Protocol2Response{}, errInvalidRuntimeRequest
	}
	if !validRuntimePath(path) || !validRuntimePath(payload) || !validRuntimePath(programmed) || !validPartsComposition(c, id) || len(parts) != len(c.Parts) || c.Layout != expansion.AtariStVideoLayout || !protocol2Identifier.MatchString(link.ROMID) || !link.ValidFor(corepackage.Descriptor{Format: 3, ROM: &corepackage.ROM{ID: link.ROMID, Role: link.Role, SHA256: link.MapSHA256, SourceSize: link.SourceSize}}) {
		return Protocol2Response{}, errInvalidRuntimeRequest
	}
	for i, p := range parts {
		if p.Role != c.Parts[i].Role || !validRuntimePath(p.Path) {
			return Protocol2Response{}, errInvalidRuntimeRequest
		}
	}
	before, err := client.Protocol2Status(ctx)
	if err != nil {
		return Protocol2Response{}, protocol2MutationError{error: err, attempted: false}
	}
	if before.Capabilities.ROMLinking != 1 {
		return Protocol2Response{}, protocol2MutationError{error: errInvalidRuntimeResponse, attempted: false}
	}
	line, attempted, err := client.callRawTracked(ctx, struct {
		InitialMedia   *InitialMediaRequest       `json:"initial_media,omitempty"`
		Protocol       int                        `json:"protocol"`
		Operation      string                     `json:"operation"`
		PackagePath    string                     `json:"package_path"`
		PackageID      string                     `json:"package_id"`
		Parts          []PartPath                 `json:"parts"`
		PayloadPath    string                     `json:"payload_path"`
		Composition    expansion.PartsComposition `json:"composition"`
		ProgrammedPath string                     `json:"programmed_path"`
		ROMLink        protocol2ROMLink           `json:"rom_link"`
	}{initial, 2, "load_rom_composed_core", path, id, parts, payload, c, programmed, protocol2ROMLinkFromIdentity(link)})
	if err != nil {
		return Protocol2Response{}, protocol2MutationError{error: err, attempted: attempted}
	}
	response, err := decodeProtocol2Response(line)
	if err == nil && response.OK {
		if response.State != "running_development" || response.Execution != "development" || response.ActivePackage == nil || response.ActivePackage.PackageID != id || !reflect.DeepEqual(response.ActivePackage.PartsComposition, &c) || !reflect.DeepEqual(response.ActivePackage.ROMLink, &link) || response.ActivePackage.Composition != nil || response.ActivePackage.SlotComposition != nil || response.InspectedPackage != nil || !initialRequestMatches(response, initial) {
			err = errInvalidRuntimeResponse
		}
	}
	if err != nil {
		return Protocol2Response{}, protocol2MutationError{error: err, attempted: true}
	}
	return response, nil
}
