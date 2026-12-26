package corepackage

import "github.com/fes-system/fes/sources/software/corepackage/internal/generated"

// SupportedCoreV2ABI accepts only fes.core versions understood by this host.
func SupportedCoreV2ABI(abi Contract) bool {
	return abi.ID == generated.FesCoreABIID && abi.Major == int64(generated.FesCoreABIMajor) &&
		abi.Minor >= 0 && abi.Minor <= int64(generated.FesCoreABIMinor)
}
