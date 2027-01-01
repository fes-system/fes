package hostclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"mime/multipart"
	"net/http"
	"net/url"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// CoreVideoPartArchive carries one profile-bound video companion archive to upload
// with a core package.
type CoreVideoPartArchive struct {
	Profile string
	Archive []byte
}

// CorePackage reads an installed package's immutable identity and descriptor.
// It does not depend on the current library filter or next-start selection.
func (c *Client) CorePackage(ctx context.Context, id string) (corepackage.Inspection, error) {
	if protocol.ValidateDigest(id) != nil {
		return corepackage.Inspection{}, fmt.Errorf("invalid package identity")
	}
	var result corepackage.Inspection
	if err := c.getJSON(ctx, "/api/v1/core-packages/"+url.PathEscape(id), &result); err != nil {
		return result, err
	}
	if result.PackageID != id || result.Descriptor.Core.ID == "" {
		return corepackage.Inspection{}, fmt.Errorf("installed package identity changed")
	}
	return result, nil
}

// ImportCorePackage uploads a verified core package archive to POST /api/v1/core-packages.
func (c *Client) ImportCorePackage(ctx context.Context, archive []byte) (corepackage.Inspection, error) {
	if c == nil {
		return corepackage.Inspection{}, fmt.Errorf("host client is nil")
	}
	if len(archive) < 1 || int64(len(archive)) > corepackage.MaxArchiveSize {
		return corepackage.Inspection{}, fmt.Errorf("core package archive size %d out of range", len(archive))
	}
	return c.postCorePackageImport(ctx, "/api/v1/core-packages", "application/octet-stream", archive)
}

// ImportCorePackageWithVideoParts atomically imports video companions and a core
// package archive. When parts is empty, it delegates to ImportCorePackage.
func (c *Client) ImportCorePackageWithVideoParts(ctx context.Context, archive []byte, parts []CoreVideoPartArchive) (corepackage.Inspection, error) {
	if c == nil {
		return corepackage.Inspection{}, fmt.Errorf("host client is nil")
	}
	if len(archive) < 1 || int64(len(archive)) > corepackage.MaxArchiveSize {
		return corepackage.Inspection{}, fmt.Errorf("core package archive size %d out of range", len(archive))
	}
	if len(parts) == 0 {
		return c.ImportCorePackage(ctx, archive)
	}
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	corePart, err := writer.CreateFormFile("core", "core.fcore")
	if err != nil {
		return corepackage.Inspection{}, err
	}
	if _, err := corePart.Write(archive); err != nil {
		return corepackage.Inspection{}, err
	}
	for _, vp := range parts {
		field := "video_part:" + vp.Profile
		vpPart, err := writer.CreateFormFile(field, vp.Profile+".tar")
		if err != nil {
			return corepackage.Inspection{}, err
		}
		if _, err := vpPart.Write(vp.Archive); err != nil {
			return corepackage.Inspection{}, err
		}
	}
	if err := writer.Close(); err != nil {
		return corepackage.Inspection{}, err
	}
	return c.postCorePackageImport(ctx, "/api/v1/core-packages/with-video-parts", writer.FormDataContentType(), body.Bytes())
}

func (c *Client) postCorePackageImport(ctx context.Context, path, contentType string, payload []byte) (corepackage.Inspection, error) {
	req, err := c.NewRequest(ctx, http.MethodPost, path, bytes.NewReader(payload))
	if err != nil {
		return corepackage.Inspection{}, err
	}
	req.ContentLength = int64(len(payload))
	req.Header.Set("Content-Type", contentType)
	req.Header.Set("Accept", "application/json")
	resp, err := c.libraryOperation().httpClient.Do(req)
	if err != nil {
		return corepackage.Inspection{}, err
	}
	defer resp.Body.Close()
	body, err := ReadResponseBody(resp, maxResponseBytes)
	if err != nil {
		return corepackage.Inspection{}, err
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusCreated {
		return corepackage.Inspection{}, APIStatusError(resp.StatusCode, body)
	}
	var result corepackage.Inspection
	if err := json.Unmarshal(body, &result); err != nil {
		return corepackage.Inspection{}, fmt.Errorf("decode core package import response: %w", err)
	}
	if protocol.ValidateDigest(result.PackageID) != nil || result.Descriptor.Core.ID == "" {
		return corepackage.Inspection{}, fmt.Errorf("invalid core package import response")
	}
	return result, nil
}

// TargetCapabilities returns the connected target runtime's live board and contract capabilities.
func (c *Client) TargetCapabilities(ctx context.Context) (protocol.TargetCapabilities, error) {
	if c == nil {
		return protocol.TargetCapabilities{}, fmt.Errorf("host client is nil")
	}
	var result protocol.TargetCapabilities
	if err := c.getJSON(ctx, "/api/v1/target/capabilities", &result); err != nil {
		return protocol.TargetCapabilities{}, err
	}
	if result.Platform == "" || result.ProgrammingProfiles == nil || result.ABIs == nil {
		return protocol.TargetCapabilities{}, fmt.Errorf("incomplete target capabilities response")
	}
	return result, nil
}

// TargetCoreSelections returns the selected packages on the connected target.
func (c *Client) TargetCoreSelections(ctx context.Context) ([]protocol.KitCoreSelection, error) {
	if c == nil {
		return nil, fmt.Errorf("host client is nil")
	}
	var wire struct {
		Selections []protocol.KitCoreSelection `json:"selections"`
	}
	if err := c.getJSON(ctx, "/api/v1/target/core-selections", &wire); err != nil {
		return nil, err
	}
	if wire.Selections == nil {
		return []protocol.KitCoreSelection{}, nil
	}
	return wire.Selections, nil
}

// TargetCorePackages returns installed packages and active selections on the connected target.
func (c *Client) TargetCorePackages(ctx context.Context) (protocol.KitCorePackages, error) {
	if c == nil {
		return protocol.KitCorePackages{}, fmt.Errorf("host client is nil")
	}
	var result protocol.KitCorePackages
	if err := c.getJSON(ctx, "/api/v1/target/core-packages", &result); err != nil {
		return protocol.KitCorePackages{}, err
	}
	if result.Packages == nil {
		result.Packages = []corepackage.Inspection{}
	}
	if result.Selections == nil {
		result.Selections = []protocol.KitCoreSelection{}
	}
	return result, nil
}

// SelectTargetCorePackage installs (if needed) and selects packageID for coreID
// on the connected target for future launches. The host copies the package to
// the kit, one core at a time, so a pick can wait behind another one: it gets
// the time of a library change, as the import before it does.
func (c *Client) SelectTargetCorePackage(ctx context.Context, coreID, packageID string) (protocol.KitCoreSelection, error) {
	if c == nil {
		return protocol.KitCoreSelection{}, fmt.Errorf("host client is nil")
	}
	if coreID == "" || protocol.ValidateDigest(packageID) != nil {
		return protocol.KitCoreSelection{}, fmt.Errorf("invalid target core selection input")
	}
	var result protocol.KitCoreSelection
	err := c.libraryOperation().doJSON(ctx, http.MethodPut, "/api/v1/target/core-selections/"+url.PathEscape(coreID), map[string]string{"package_id": packageID}, &result)
	if err != nil {
		return protocol.KitCoreSelection{}, err
	}
	if result.CoreID != coreID || result.PackageID != packageID {
		return protocol.KitCoreSelection{}, fmt.Errorf("target core selection identity mismatch")
	}
	return result, nil
}

// DeselectTargetCorePackage removes coreID's future-launch selection on the connected target.
func (c *Client) DeselectTargetCorePackage(ctx context.Context, coreID, expectedPackageID string) (protocol.KitCoreDeselectResult, error) {
	if c == nil {
		return protocol.KitCoreDeselectResult{}, fmt.Errorf("host client is nil")
	}
	if coreID == "" || (expectedPackageID != "" && protocol.ValidateDigest(expectedPackageID) != nil) {
		return protocol.KitCoreDeselectResult{}, fmt.Errorf("invalid target core deselection input")
	}
	var result protocol.KitCoreDeselectResult
	req := protocol.KitCoreDeselectRequest{ExpectedPackageID: expectedPackageID}
	if err := c.libraryOperation().doJSON(ctx, http.MethodDelete, "/api/v1/target/core-selections/"+url.PathEscape(coreID), req, &result); err != nil {
		return protocol.KitCoreDeselectResult{}, err
	}
	if result.CoreID != coreID {
		return protocol.KitCoreDeselectResult{}, fmt.Errorf("target core deselection identity mismatch")
	}
	return result, nil
}

// RemoveTargetCorePackage deletes an unselected, non-running durable core package on the connected target.
func (c *Client) RemoveTargetCorePackage(ctx context.Context, packageID string) error {
	if c == nil {
		return fmt.Errorf("host client is nil")
	}
	if protocol.ValidateDigest(packageID) != nil {
		return fmt.Errorf("invalid target core package identity")
	}
	return c.libraryOperation().doJSONStatuses(ctx, http.MethodDelete, "/api/v1/target/core-packages/"+url.PathEscape(packageID), nil, nil, http.StatusNoContent)
}

// PruneTargetCorePackages removes unselected, non-running durable core packages on the connected target.
func (c *Client) PruneTargetCorePackages(ctx context.Context) (protocol.KitCorePruneResult, error) {
	if c == nil {
		return protocol.KitCorePruneResult{}, fmt.Errorf("host client is nil")
	}
	var result protocol.KitCorePruneResult
	if err := c.libraryOperation().doJSON(ctx, http.MethodPost, "/api/v1/target/core-packages/prune", nil, &result); err != nil {
		return protocol.KitCorePruneResult{}, err
	}
	if result.RemovedPackageIDs == nil {
		result.RemovedPackageIDs = []string{}
	}
	return result, nil
}
