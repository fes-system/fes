package appliancedata

import "errors"

const DefaultDiskDevice = "/dev/mmcblk0"

// ErrExpandBlocked reports that data-partition expansion is blocked while an
// OS update is pending, on trial, or corrupt.
var ErrExpandBlocked = errors.New("appliance data expand blocked by update state")

// ErrNothingToExpand reports that the disk has no usable trailing space to
// expand or create FESDATA3.
var ErrNothingToExpand = errors.New("data partition already fills disk")

// DataPartitionStatus describes whether FESDATA3 can be expanded or created
// in trailing unallocated space on the target disk.
type DataPartitionStatus struct {
	Available       bool   `json:"available"`
	Action          string `json:"action"`
	CanExpand       bool   `json:"can_expand"`
	BlockedReason   string `json:"blocked_reason,omitempty"`
	Reason          string `json:"reason,omitempty"`
	PartitionIndex  int    `json:"partition_index,omitempty"`
	CurrentBytes    uint64 `json:"current_bytes"`
	TargetBytes     uint64 `json:"target_bytes"`
	DiskBytes       uint64 `json:"disk_bytes"`
	ExpandableBytes uint64 `json:"expandable_bytes"`
	DiskFreeBytes   uint64 `json:"disk_free_bytes,omitempty"`
	DiskTotalBytes  uint64 `json:"disk_total_bytes,omitempty"`
}

// ExpandResult summarizes a completed Linux data-partition expansion or creation.
type ExpandResult struct {
	Action string              `json:"action"`
	Status DataPartitionStatus `json:"status"`
}
