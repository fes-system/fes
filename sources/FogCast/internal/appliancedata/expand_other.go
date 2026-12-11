//go:build !linux

package appliancedata

import "errors"

// ExpandConfig configures InspectDataPartition and ExpandDataPartition.
type ExpandConfig struct {
	DiskPath          string
	Label             string
	MountConfig       Config
	EvaluateGate      func() (Gate, error)
	SkipPartitionWait bool
}

// InspectDataPartition reports unsupported outside Linux.
func InspectDataPartition(ExpandConfig) (DataPartitionStatus, error) {
	return DataPartitionStatus{}, errors.New("data partition inspection requires Linux")
}

// ExpandDataPartition reports unsupported outside Linux.
func ExpandDataPartition(ExpandConfig) (ExpandResult, error) {
	return ExpandResult{}, errors.New("data partition expansion requires Linux")
}
