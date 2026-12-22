package protocol

import "github.com/fes-system/fes/sources/software/corepackage"

const (
	CodeCorePackageStoreUnavailable ErrorCode = "CORE_PACKAGE_STORE_UNAVAILABLE"
	CodeCorePackageNotFound         ErrorCode = "CORE_PACKAGE_NOT_FOUND"
	CodeCoreSelectionConflict       ErrorCode = "CORE_SELECTION_CONFLICT"
	CodeCorePackageSelected         ErrorCode = "CORE_PACKAGE_SELECTED"
	CodeCorePackageInUse            ErrorCode = "CORE_PACKAGE_IN_USE"
)

// KitCorePackages lists durable installations, independently of the active FPGA.
// Factory packages remain part of the base image rather than this store.
type KitCorePackages struct {
	Packages   []corepackage.Inspection `json:"packages"`
	Selections []KitCoreSelection       `json:"selections"`
}

type KitCoreInstall struct {
	Package corepackage.Inspection `json:"package"`
	Created bool                   `json:"created"`
}

// KitCoreSelection affects future launches only. It conveys no execution lease.
type KitCoreSelection struct {
	CoreID    string `json:"core_id"`
	PackageID string `json:"package_id"`
}

type KitCoreSelectionRequest struct {
	ExpectedPackageID string `json:"expected_package_id"`
	PackageID         string `json:"package_id"`
}

type KitCoreDeselectRequest struct {
	ExpectedPackageID string `json:"expected_package_id"`
}

type KitCoreDeselectResult struct {
	CoreID  string `json:"core_id"`
	Removed bool   `json:"removed"`
}

type KitCorePruneResult struct {
	RemovedPackageIDs []string `json:"removed_package_ids"`
}

// RuntimeABI describes one ABI and its supported runtime interfaces.
type RuntimeABI struct {
	ID         string             `json:"id"`
	Major      uint16             `json:"major"`
	Minor      uint16             `json:"minor"`
	Interfaces []RuntimeInterface `json:"interfaces"`
}

// TargetCapabilities reports the board platform, programming profiles, and
// ABI/interface contracts supported by the connected target runtime.
type TargetCapabilities struct {
	Platform            string       `json:"platform"`
	ProgrammingProfiles []string     `json:"programming_profiles"`
	ABIs                []RuntimeABI `json:"abis"`
	// MediaExtension reports that MediaExtensionHeader picks the type a file
	// is loaded as. Kit software without it takes every file as the core's
	// first type.
	MediaExtension bool `json:"media_extension,omitempty"`
}
