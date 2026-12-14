package targetclient

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

// InstalledCorePackages reads durable installations without claiming the kit.
func (c *Client) InstalledCorePackages(ctx context.Context) (protocol.KitCorePackages, error) {
	var result protocol.KitCorePackages
	if err := c.doJSON(ctx, http.MethodGet, "/v1/core-packages", nil, &result); err != nil {
		return result, err
	}
	if result.Packages == nil || result.Selections == nil {
		return protocol.KitCorePackages{}, fmt.Errorf("incomplete installed core inventory response")
	}
	packages := make(map[string]string, len(result.Packages))
	for _, value := range result.Packages {
		if !validInstalledCorePackage(value) {
			return protocol.KitCorePackages{}, fmt.Errorf("invalid installed core package response")
		}
		if _, exists := packages[value.PackageID]; exists {
			return protocol.KitCorePackages{}, fmt.Errorf("duplicate installed package identity")
		}
		packages[value.PackageID] = value.Descriptor.Core.ID
	}
	if err := validateCoreSelections(result.Selections); err != nil {
		return protocol.KitCorePackages{}, err
	}
	for _, selection := range result.Selections {
		if packages[selection.PackageID] != selection.CoreID {
			return protocol.KitCorePackages{}, fmt.Errorf("selection does not identify an installed package for its core")
		}
	}
	return result, nil
}

// Capabilities reads the target runtime's live board, programming profiles, and ABI contracts.
func (c *Client) Capabilities(ctx context.Context) (protocol.TargetCapabilities, error) {
	var result protocol.TargetCapabilities
	if err := c.doJSON(ctx, http.MethodGet, "/v1/capabilities", nil, &result); err != nil {
		return protocol.TargetCapabilities{}, err
	}
	if result.Platform == "" || result.ProgrammingProfiles == nil || result.ABIs == nil {
		return protocol.TargetCapabilities{}, fmt.Errorf("incomplete target capabilities response")
	}
	return result, nil
}

// CoreSelections reads the target's durable per-core selections.
func (c *Client) CoreSelections(ctx context.Context) ([]protocol.KitCoreSelection, error) {
	var result []protocol.KitCoreSelection
	if err := c.doJSON(ctx, http.MethodGet, "/v1/core-selections", nil, &result); err != nil {
		return nil, err
	}
	if result == nil {
		return nil, fmt.Errorf("incomplete core selection inventory response")
	}
	if err := validateCoreSelections(result); err != nil {
		return nil, err
	}
	return result, nil
}

// InstallCorePackage transfers an immutable package independently of execution.
// The caller supplies the identity from its local inspection; success does not
// select or activate it. A lost reply must be reconciled using inventory.
func (c *Client) InstallCorePackage(ctx context.Context, size int64, content io.Reader, expectedPackageID string) (protocol.KitCoreInstall, error) {
	if size < 1 || size > corepackage.MaxArchiveSize || content == nil || !lowerHex(expectedPackageID, 64) {
		return protocol.KitCoreInstall{}, fmt.Errorf("invalid core package installation input")
	}
	var result protocol.KitCoreInstall
	if err := c.corePackageRequest(ctx, http.MethodPost, "/v1/core-packages", "application/octet-stream", size, content, &result); err != nil {
		return result, err
	}
	if !validInstalledCorePackage(result.Package) || result.Package.PackageID != expectedPackageID {
		return protocol.KitCoreInstall{}, fmt.Errorf("installed core identity does not match requested package")
	}
	return result, nil
}

// SelectCorePackage changes only future launch selection using an explicit
// expected identity. It neither claims a kit lease nor retries the mutation.
func (c *Client) SelectCorePackage(ctx context.Context, coreID, expectedPackageID, packageID string) (protocol.KitCoreSelection, error) {
	if !romStatusIDRE.MatchString(coreID) || !lowerHex(packageID, 64) || (expectedPackageID != "" && !lowerHex(expectedPackageID, 64)) {
		return protocol.KitCoreSelection{}, fmt.Errorf("invalid core package selection input")
	}
	body, err := json.Marshal(protocol.KitCoreSelectionRequest{ExpectedPackageID: expectedPackageID, PackageID: packageID})
	if err != nil {
		return protocol.KitCoreSelection{}, err
	}
	var result protocol.KitCoreSelection
	if err := c.corePackageRequest(ctx, http.MethodPut, "/v1/core-selections/"+coreID, "application/json", int64(len(body)), bytes.NewReader(body), &result); err != nil {
		return result, err
	}
	if result.CoreID != coreID || result.PackageID != packageID {
		return protocol.KitCoreSelection{}, fmt.Errorf("selected core identity does not match requested package")
	}
	return result, nil
}

// DeselectCorePackage removes a core's writable selection using CAS on expectedPackageID.
func (c *Client) DeselectCorePackage(ctx context.Context, coreID, expectedPackageID string) (protocol.KitCoreDeselectResult, error) {
	if !romStatusIDRE.MatchString(coreID) || (expectedPackageID != "" && !lowerHex(expectedPackageID, 64)) {
		return protocol.KitCoreDeselectResult{}, fmt.Errorf("invalid core package deselection input")
	}
	body, err := json.Marshal(protocol.KitCoreDeselectRequest{ExpectedPackageID: expectedPackageID})
	if err != nil {
		return protocol.KitCoreDeselectResult{}, err
	}
	var result protocol.KitCoreDeselectResult
	if err := c.corePackageRequest(ctx, http.MethodDelete, "/v1/core-selections/"+coreID, "application/json", int64(len(body)), bytes.NewReader(body), &result); err != nil {
		return result, err
	}
	if result.CoreID != coreID {
		return protocol.KitCoreDeselectResult{}, fmt.Errorf("deselected core identity does not match requested core")
	}
	return result, nil
}

// RemoveCorePackage removes an unselected, non-running durable core package.
func (c *Client) RemoveCorePackage(ctx context.Context, packageID string) error {
	if !lowerHex(packageID, 64) {
		return fmt.Errorf("invalid core package identity")
	}
	return c.corePackageRequest(ctx, http.MethodDelete, "/v1/core-packages/"+packageID, "", 0, nil, nil)
}

// PruneCorePackages removes unselected, non-running durable core packages.
func (c *Client) PruneCorePackages(ctx context.Context) (protocol.KitCorePruneResult, error) {
	var result protocol.KitCorePruneResult
	if err := c.corePackageRequest(ctx, http.MethodPost, "/v1/core-packages/prune", "", 0, nil, &result); err != nil {
		return result, err
	}
	if result.RemovedPackageIDs == nil {
		return protocol.KitCorePruneResult{}, fmt.Errorf("incomplete core prune response")
	}
	return result, nil
}

func (c *Client) corePackageRequest(ctx context.Context, method, path, contentType string, size int64, content io.Reader, result any) error {
	var body io.Reader
	if content != nil {
		body = readOnlyReader{Reader: content}
	}
	request, err := http.NewRequestWithContext(ctx, method, c.endpoint(path, nil).String(), body)
	if err != nil {
		return fmt.Errorf("create package request: %w", err)
	}
	if content != nil {
		request.ContentLength = size
	}
	request.Header.Set("Authorization", "Bearer "+c.token)
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	response, err := c.httpClient.Do(request)
	if err != nil {
		if response != nil && response.Body != nil {
			_ = response.Body.Close()
		}
		return fmt.Errorf("send package request: %w", err)
	}
	defer response.Body.Close()
	return decodeResponse(response, result)
}

func validInstalledCorePackage(value corepackage.Inspection) bool {
	return lowerHex(value.PackageID, 64) && corepackage.ValidateDescriptor(value.Descriptor) == nil
}

func validateCoreSelections(values []protocol.KitCoreSelection) error {
	cores := make(map[string]bool, len(values))
	for _, value := range values {
		if !romStatusIDRE.MatchString(value.CoreID) || !lowerHex(value.PackageID, 64) || cores[value.CoreID] {
			return fmt.Errorf("invalid core selection response")
		}
		cores[value.CoreID] = true
	}
	return nil
}
