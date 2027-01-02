// SPDX-License-Identifier: GPL-3.0-or-later

package shell

import (
	"context"
	"net/netip"
	"time"
)

// FATCheckReport summarizes a FAT32 filesystem check and optional repair.
type FATCheckReport struct {
	Label               string
	TotalClusters       uint64
	FreeClusters        uint64
	UsedClusters        uint64
	BadClusters         uint64
	DirtyBefore         bool
	DirtyAfter          bool
	FATCopies           int
	FATCopyMismatches   uint64
	FSInfoValid         bool
	FSInfoMismatch      bool
	FSInfoRepaired      bool
	FilesChecked        uint64
	DirsChecked         uint64
	CrossLinkedClusters uint64
	OrphanClusters      uint64
	BrokenChains        uint64
	InvalidEntries      uint64
	Issues              []string
	Repairs             []string
	Clean               bool
}

// Ext4CheckReport summarizes a read-only ext4 consistency verification.
type Ext4CheckReport struct {
	Label                string
	UUID                 string
	BlockSize            uint32
	TotalBlocks          uint64
	FreeBlocks           uint64
	TotalInodes          uint32
	FreeInodes           uint32
	GroupCount           uint32
	CleanState           bool
	HasErrorsFlag        bool
	NeedsJournalRecovery bool
	MetadataCsumEnabled  bool
	SuperblockCsumOK     bool
	GroupDescCsumErrors  uint32
	RootInodeOK          bool
	Issues               []string
	Clean                bool
}

// FSCheckScheduleStatus summarizes pending FES/FSCK.REQ and the last FES/FSCK.LOG.
type FSCheckScheduleStatus struct {
	Pending       bool
	PendingTarget string
	PendingReturn string
	PendingError  string
	LastLog       string
	HasLastLog    bool
}

// FSCheckOps holds optional filesystem check, sync, and offline boot repair callbacks.
type FSCheckOps struct {
	CheckFAT       func(ctx context.Context, fix bool) (FATCheckReport, error)
	CheckExt4      func(ctx context.Context) (Ext4CheckReport, error)
	Sync           func(ctx context.Context) error
	ScheduleStatus func(ctx context.Context) (FSCheckScheduleStatus, error)
	Schedule       func(ctx context.Context, target, returnOS string, rebootNow bool) (FSCheckScheduleStatus, error)
	CancelSchedule func(ctx context.Context) (bool, error)
}

// PingResult describes one ICMPv4 echo reply.
type PingResult struct {
	Target netip.Addr
	Seq    uint16
	Bytes  int
	TTL    uint8
	RTT    time.Duration
}

// NTPStatus summarizes SNTP synchronization state.
type NTPStatus struct {
	Synced    bool
	LastSync  time.Time
	Server    string
	RTT       time.Duration
	SyncCount uint64
	ErrorCnt  uint64
	LastErr   string
}

// NetDiagOps holds optional ping, DNS lookup, and SNTP callbacks.
type NetDiagOps struct {
	Ping      func(ctx context.Context, target netip.Addr, id, seq uint16, timeout time.Duration) (PingResult, error)
	ResolveA  func(ctx context.Context, host string, server string) ([]netip.Addr, error)
	NTPStatus func() (NTPStatus, bool)
	NTPSync   func(ctx context.Context) (NTPStatus, error)
}

// USBDeviceInfo summarizes one enumerated USB device.
type USBDeviceInfo struct {
	Address uint8
	Vendor  uint16
	Product uint16
	Class   uint8
	Speed   string
	Name    string
}

// USBSummary summarizes USB input mode, counts, and enumerated devices.
type USBSummary struct {
	Mode      string
	Keyboards int
	Mice      int
	Gamepads  int
	Polls     uint64
	Errors    uint64
	Devices   []USBDeviceInfo
}

// HDMISummary summarizes ADV7513 transmitter and sink status.
type HDMISummary struct {
	ChipRev      uint8
	HPD          bool
	MonitorSense bool
	PLLLocked    bool
	VIC          uint8
	Width        int
	Height       int
	Audio48k     bool
	EDIDPresent  bool
	Manufacturer string
	MonitorName  string
}

// BTDeviceInfo summarizes one bonded or connected Bluetooth device.
type BTDeviceInfo struct {
	Address   string
	Name      string
	Kind      string
	Connected bool
	Bonded    bool
	Slot      int
}

// BTSummary summarizes Bluetooth dongle, pairing state, and devices.
type BTSummary struct {
	DongleConnected bool
	DongleName      string
	PairingActive   bool
	PairingRemain   time.Duration
	ConnectedCount  int
	Devices         []BTDeviceInfo
}

// USBStorageStatus summarizes the hotpluggable /usb0 Mass Storage drive.
type USBStorageStatus struct {
	Present    bool
	Mounted    bool
	Ejected    bool
	Address    uint8
	Vendor     string
	Product    string
	Label      string
	TotalBytes uint64
	FreeBytes  uint64
	Writable   bool
	Error      string
}

// AudioSummary summarizes HDMI audio enablement and PR-shell 48 kHz stereo FIFO state.
type AudioSummary struct {
	HDMIAvailable bool
	HDMIAudio48k  bool
	HDMIHPD       bool
	HDMIPLLLocked bool
	PRSession     bool
	PRScanout     bool
	FIFOSupported bool
	FIFODepth     int
	FIFOLevel     int
	FIFOFull      bool
	FIFOEmpty     bool
	SampleRateHz  int
}

// HardwareOps holds optional USB, HDMI, Audio, and Bluetooth inspection/control callbacks.
type HardwareOps struct {
	USBInfo          func() (USBSummary, bool)
	USBStorageStatus func() (USBStorageStatus, bool)
	USBStorageEject  func(ctx context.Context) error
	HDMIStatus       func() (HDMISummary, bool)
	HDMIReinit       func(ctx context.Context) (HDMISummary, error)
	AudioStatus      func() (AudioSummary, bool)
	AudioTest        func(ctx context.Context, pcm48kStereo []int16) error
	BTStatus         func() (BTSummary, bool)
	BTStartPairing   func(duration time.Duration) error
	BTStopPairing    func() error
	BTForget         func(ctx context.Context, addr string) error
}

// CoreMediaUnit describes one media slot on the active core.
type CoreMediaUnit struct {
	Unit     uint8
	Name     string
	Format   string
	Inserted bool
	Dirty    bool
}

// CoreSummary summarizes the currently loaded/running FPGA core session.
type CoreSummary struct {
	State       string
	Owner       uint64
	Generation  uint64
	CoreID      string
	PackageID   string
	PRShellPkg  string
	ROMReceipt  string
	DiskSHA256  string
	DiskBytes   int
	TapeSHA256  string
	TapeBytes   int
	LastError   string
	MediaUnits  []CoreMediaUnit
}

// CoreOps holds optional core inspection and stop callbacks.
type CoreOps struct {
	Status func() (CoreSummary, bool)
	Stop   func(ctx context.Context) error
}

// PackageInstallResult describes the outcome of installing a .fcore archive.
type PackageInstallResult struct {
	CoreID         string
	Version        string
	PackageID      string
	Created        bool
	Selected       bool
	RefreshWarning string
}

// PackageOps holds optional package install/selection/removal/refresh callbacks.
type PackageOps struct {
	Install func(ctx context.Context, data []byte, selectAfter bool) (PackageInstallResult, error)
	Select  func(ctx context.Context, coreID, packageID string) error
	Remove  func(ctx context.Context, packageID string) error
	Refresh func(ctx context.Context) error
}

// SSHConfigSummary describes saved FES/SSH.JSON without exposing secret values.
type SSHConfigSummary struct {
	Configured     bool
	Running        bool
	ListenAddr     string
	Port           uint16
	Username       string
	HasPassword    bool
	AuthorizedKeys int
}

// SSHOps holds optional FES/SSH.JSON inspection and update callbacks. An update
// also changes the running server.
type SSHOps struct {
	Status      func(ctx context.Context) (SSHConfigSummary, error)
	Enable      func(ctx context.Context, username, password string, port uint16) error
	SetPassword func(ctx context.Context, password string) error
	SetPort     func(ctx context.Context, port uint16) error
	Disable     func(ctx context.Context) error
}

// DevModeStatus summarizes persisted fogcast/dev-mode.json state.
type DevModeStatus struct {
	Enabled bool
	Hold    bool
}

// DevModeOps holds optional live Developer Mode inspection and update callbacks.
type DevModeOps struct {
	Get func(ctx context.Context) (DevModeStatus, error)
	Set func(ctx context.Context, enabled, hold bool) (DevModeStatus, error)
}

// BootRollbackResult summarizes a dual-boot FES/UPLOAD.BAK -> FES/UPLOAD.BIN rollback.
type BootRollbackResult struct {
	SHA256       string
	TrialCleared bool
	Rebooting    bool
}

// SMBMountRequest specifies one SMB2/SMB3 share mount or saved config request.
type SMBMountRequest struct {
	Share     string
	Username  string
	Password  string
	Domain    string
	ReadOnly  bool
	AutoMount bool
	Save      bool
}

// SMBSavedConfig summarizes saved FES/SMB.JSON without exposing the password.
type SMBSavedConfig struct {
	Share       string
	Username    string
	Domain      string
	HasPassword bool
	ReadOnly    bool
	AutoMount   bool
}

// SMBStatus summarizes the active /smb0 mount and optional saved config.
type SMBStatus struct {
	Mounted     bool
	MountPath   string
	Share       string
	Username    string
	Domain      string
	HasPassword bool
	ReadOnly    bool
	LastError   string
	Saved       *SMBSavedConfig
}

// SMBOps holds optional /smb0 mount/unmount and FES/SMB.JSON persistence callbacks.
type SMBOps struct {
	Status  func(ctx context.Context) (SMBStatus, error)
	Mount   func(ctx context.Context, req SMBMountRequest) (SMBStatus, error)
	Unmount func(ctx context.Context) error
	Save    func(ctx context.Context, req SMBMountRequest) (SMBSavedConfig, error)
	Clear   func(ctx context.Context) error
}

// StorageSummary describes the FESDATA3 partition and unused staged temp files.
type StorageSummary struct {
	Available       bool
	Action          string
	CanExpand       bool
	Reason          string
	PartitionIndex  int
	CurrentBytes    uint64
	TargetBytes     uint64
	DiskBytes       uint64
	ExpandableBytes uint64
	DiskTotalBytes  uint64
	DiskFreeBytes   uint64
	CleanupAvail    bool
	UnusedObjects   int64
	UnusedBytes     int64
}

// StorageExpandResult summarizes a FESDATA3 expand or create action.
type StorageExpandResult struct {
	Action  string
	Storage StorageSummary
}

// StorageCleanupResult summarizes removal of unused staged upload temp files.
type StorageCleanupResult struct {
	DeletedObjects int64
	DeletedBytes   int64
	Storage        StorageSummary
}

// StorageOps holds optional FESDATA3 status, expand, and temp-file cleanup callbacks.
type StorageOps struct {
	Status  func(ctx context.Context) (StorageSummary, error)
	Expand  func(ctx context.Context) (StorageExpandResult, error)
	Cleanup func(ctx context.Context) (StorageCleanupResult, error)
}
