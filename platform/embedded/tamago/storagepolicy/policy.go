// SPDX-License-Identifier: GPL-3.0-or-later

// Package storagepolicy binds a writable FAT mount to trusted boot-media
// identity and protected files. It supplies no storage lease or activation grant.
package storagepolicy

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"path"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/fes-system/fes/platform/embedded/tamago/block"
	"github.com/fes-system/fes/platform/embedded/tamago/fat"
	"github.com/fes-system/fes/platform/embedded/tamago/sdhci"
)

// MountMode selects how storagepolicy authenticates the underlying SD card and partition layout.
type MountMode string

const (
	// ModePinned requires the exact compile-time card CID, MBR hash, and protected recovery files.
	ModePinned MountMode = "pinned"
	// ModeAppliance permits swappable SD cards with valid non-overlapping FAT32 MBR geometry.
	ModeAppliance MountMode = "appliance"
)

const (
	defaultMinApplianceSectors uint64 = 65536
	maxCardSectors             uint64 = 1 << 32
)

// ErrWriteProtected is returned when an appliance mount blocks writes or renames
// targeting boot/firmware/Linux system paths or protected directory prefixes.
var ErrWriteProtected = errors.New("storage policy: path is write-protected")

// AppliancePolicy configures swappable-card mounting without build-time CID/MBR pinning.
// Zero-valued fields use safe defaults (65536..1<<32 sectors, sole FAT32 partition,
// verified backup boot sector, no CID/file pins).
type AppliancePolicy struct {
	RequireCID                bool
	AllowAdditionalPartitions bool
	SkipBootBackupCheck       bool
	AllowDirtyBootByte        bool
	MinSectors                uint64
	MaxSectors                uint64
	ProtectedFiles            []string
	WriteProtectedPaths       []string
	ProtectedPrefixes         []string
}

// DualBootAppliancePolicy returns the storage policy for shared Linux + TamaGo
// dual-boot SD cards: allows additional Linux partitions, requires non-trivial
// CID, verifies boot FIT payloads, permits Linux vfat BS_Reserved1 dirty/I/O
// bits on the primary boot sector, and blocks writes/removals/renames on shared
// boot/Linux artifacts and the /fogcast namespace.
func DualBootAppliancePolicy() AppliancePolicy {
	return AppliancePolicy{
		RequireCID:                true,
		AllowAdditionalPartitions: true,
		AllowDirtyBootByte:        true,
		ProtectedFiles:            []string{"u-boot.itb", "FES/UPLOAD.BIN"},
		WriteProtectedPaths: []string{
			"u-boot.itb",
			"boot.scr.uimg",
			"splash.rbf",
			"Image",
			"socfpga_agilex5_de25_nano.dtb",
			"idle.rbf",
			"FES/LINUX.ITB",
			"FES/UPLOAD.BIN",
			"FES/UPLOAD.BAK",
			"FES/UPLOAD.NEW",
			"FES/RECOVERY.JSON",
			"FES/BOOTCHAIN.JSON",
		},
		ProtectedPrefixes: []string{"fogcast"},
	}
}

// Validate checks bounds and path syntax in p.
func (p AppliancePolicy) Validate() error {
	maxSectors := p.MaxSectors
	if maxSectors == 0 {
		maxSectors = maxCardSectors
	}
	if maxSectors > maxCardSectors {
		return fmt.Errorf("storage policy: max sectors exceeds FAT32 LBA limit")
	}
	if p.MinSectors > 0 && p.MinSectors > maxSectors {
		return fmt.Errorf("storage policy: min sectors exceeds max sectors")
	}
	for _, list := range [][]string{p.ProtectedFiles, p.WriteProtectedPaths, p.ProtectedPrefixes} {
		for _, name := range list {
			if !fs.ValidPath(name) || name == "." {
				return fmt.Errorf("storage policy: invalid protected file path %q", name)
			}
		}
	}
	return nil
}

func (p AppliancePolicy) effectiveBounds() (uint64, uint64) {
	minS := p.MinSectors
	if minS == 0 {
		minS = defaultMinApplianceSectors
	}
	maxS := p.MaxSectors
	if maxS == 0 {
		maxS = maxCardSectors
	}
	return minS, maxS
}

func isZeroOrAllOnesCID(cid [15]byte) bool {
	allZero, allOnes := true, true
	for _, b := range cid {
		if b != 0x00 {
			allZero = false
		}
		if b != 0xff {
			allOnes = false
		}
	}
	return allZero || allOnes
}

type Device interface {
	block.Device
	Identity() sdhci.Identity
}

type Plan struct {
	Format         int    `json:"format"`
	Scope          string `json:"scope"`
	CID            string `json:"cid"`
	Sectors        uint64 `json:"sectors"`
	MBRSHA256      string `json:"mbr_sha256"`
	RecoveryBytes  int    `json:"recovery_bytes"`
	RecoverySHA256 string `json:"recovery_sha256"`
	FitBytes       int    `json:"fit_bytes"`
	FitSHA256      string `json:"fit_sha256"`
}

func (p Plan) Validate() error {
	hexadecimal := func(s string, n int) bool {
		v, err := hex.DecodeString(s)
		return err == nil && len(v) == n && strings.ToLower(s) == s
	}
	if p.Format != 1 || p.Scope != "nano-owned-fat-storage-v1" || !hexadecimal(p.CID, 15) ||
		p.CID == strings.Repeat("0", 30) || p.CID == strings.Repeat("f", 30) ||
		p.Sectors < 131072 || p.Sectors > 1<<32 || p.Sectors%1024 != 0 ||
		!hexadecimal(p.MBRSHA256, 32) ||
		p.RecoveryBytes <= 0 || p.RecoveryBytes > 16384 || !hexadecimal(p.RecoverySHA256, 32) ||
		p.FitBytes <= 0 || p.FitBytes > 8<<20 || !hexadecimal(p.FitSHA256, 32) {
		return fmt.Errorf("storage policy: invalid trusted card/file plan")
	}
	return nil
}

func ParsePlan(data []byte) (Plan, error) {
	var p Plan
	if len(data) == 0 || len(data) > 4096 {
		return p, fmt.Errorf("storage policy: invalid plan length")
	}
	// Reject ambiguous duplicate fields before decoding the typed contract.
	fields := json.NewDecoder(bytes.NewReader(data))
	start, err := fields.Token()
	if err != nil || start != json.Delim('{') {
		return p, fmt.Errorf("storage policy: plan object required")
	}
	seen := map[string]bool{}
	for fields.More() {
		key, err := fields.Token()
		if err != nil {
			return p, err
		}
		name, ok := key.(string)
		if !ok || seen[name] {
			return p, fmt.Errorf("storage policy: duplicate plan field")
		}
		seen[name] = true
		var value json.RawMessage
		if err := fields.Decode(&value); err != nil {
			return p, err
		}
	}
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, err
	}
	if d.Decode(new(any)) != io.EOF {
		return p, fmt.Errorf("storage policy: trailing plan data")
	}
	return p, p.Validate()
}

func (p Plan) Identity() sdhci.Identity {
	var id sdhci.Identity
	v, _ := hex.DecodeString(p.CID)
	copy(id.CID[:], v)
	id.Sectors = p.Sectors
	return id
}

type contextReader struct {
	ctx    context.Context
	source io.Reader
}

func (r contextReader) Read(b []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if len(b) > 4096 {
		b = b[:4096]
	}
	return r.source.Read(b)
}

func readFile(ctx context.Context, v *fat.Volume, name string, size int) ([]byte, error) {
	f, err := v.Open(name)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.IsDir() || info.Size() != int64(size) {
		return nil, fmt.Errorf("storage policy: %s size differs", name)
	}
	return io.ReadAll(io.LimitReader(contextReader{ctx: ctx, source: f}, int64(size)+1))
}

type confined struct {
	Device
	first, end, backup uint64
}

// partitionView presents the selected partition as a standalone block device.
// The FAT driver therefore sees the selected partition's boot sector at LBA 0
// and cannot mistake the card's MBR for a superfloppy boot sector.
type partitionView struct {
	*confined
}

func (d *partitionView) SectorCount() uint64 {
	if d == nil || d.confined == nil || d.end < d.first {
		return 0
	}
	return d.end - d.first
}

func (d *partitionView) ReadSectors(lba uint64, dst []byte) error {
	if d == nil || d.confined == nil || d.Device == nil {
		return fmt.Errorf("storage policy: missing partition device")
	}
	if err := block.CheckRange(d.SectorCount(), lba, len(dst)); err != nil {
		return err
	}
	if len(dst) == 0 {
		return nil
	}
	return d.Device.ReadSectors(d.first+lba, dst)
}

func (d *partitionView) WriteSectors(lba uint64, src []byte) error {
	if d == nil || d.confined == nil || d.Device == nil {
		return fmt.Errorf("storage policy: missing partition device")
	}
	if err := block.CheckRange(d.SectorCount(), lba, len(src)); err != nil {
		return err
	}
	if len(src) == 0 {
		return nil
	}
	return d.confined.WriteSectors(d.first+lba, src)
}

func (d *confined) WriteSectors(lba uint64, data []byte) error {
	count := uint64(len(data) / 512)
	touchesBackup := d.backup != 0 && lba <= d.backup && d.backup-lba < count
	if len(data)%512 != 0 || lba < d.first || lba > d.end || count > d.end-lba ||
		(count > 0 && (lba == d.first || touchesBackup)) {
		return fmt.Errorf("storage policy: write outside allowed partition metadata/data")
	}
	return d.Device.WriteSectors(lba, data)
}

type mbrPartition struct {
	first uint64
	count uint64
	typ   byte
}

func partitionAppliance(media Device, sectors uint64, policy AppliancePolicy) (*confined, []byte, []byte, uint64, uint64, error) {
	mbr := make([]byte, 512)
	if err := media.ReadSectors(0, mbr); err != nil {
		return nil, nil, nil, 0, 0, err
	}
	if mbr[510] != 0x55 || mbr[511] != 0xaa {
		return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: missing MBR signature")
	}
	var entries []mbrPartition
	var fatParts []mbrPartition
	for i := 0; i < 4; i++ {
		row := mbr[446+i*16 : 462+i*16]
		if bytes.Equal(row, make([]byte, 16)) {
			continue
		}
		if row[0] != 0x00 && row[0] != 0x80 {
			return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: invalid MBR boot flag 0x%02x", row[0])
		}
		first := uint64(binary.LittleEndian.Uint32(row[8:]))
		count := uint64(binary.LittleEndian.Uint32(row[12:]))
		if first == 0 || count == 0 || first >= sectors || count > sectors-first {
			return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: partition outside card")
		}
		part := mbrPartition{first: first, count: count, typ: row[4]}
		for _, prev := range entries {
			if part.first < prev.first+prev.count && prev.first < part.first+part.count {
				return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: overlapping MBR partitions")
			}
		}
		entries = append(entries, part)
		if part.typ == 0x0b || part.typ == 0x0c {
			fatParts = append(fatParts, part)
		} else if !policy.AllowAdditionalPartitions {
			return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: unexpected MBR partition type 0x%02x", part.typ)
		}
	}
	if len(fatParts) != 1 {
		return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: exactly one FAT32 MBR partition required")
	}
	target := fatParts[0]
	if target.count < defaultMinApplianceSectors {
		return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: FAT32 partition too small")
	}

	boot := make([]byte, 512)
	if err := media.ReadSectors(target.first, boot); err != nil {
		return nil, nil, nil, 0, 0, err
	}
	if boot[510] != 0x55 || boot[511] != 0xaa || binary.LittleEndian.Uint16(boot[11:]) != 512 {
		return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: invalid FAT32 boot sector")
	}
	reserved := uint64(binary.LittleEndian.Uint16(boot[14:]))
	if reserved == 0 {
		return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: invalid FAT32 reserved sectors")
	}
	backup := uint64(binary.LittleEndian.Uint16(boot[50:]))
	var backupLBA uint64
	if !policy.SkipBootBackupCheck {
		if backup == 0 || backup >= reserved {
			return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: missing bounded boot backup")
		}
		copyBoot := make([]byte, 512)
		if err := media.ReadSectors(target.first+backup, copyBoot); err != nil {
			return nil, nil, nil, 0, 0, err
		}
		if !bootSectorsMatch(boot, copyBoot, policy.AllowDirtyBootByte) {
			return nil, nil, nil, 0, 0, fmt.Errorf("storage policy: boot backup differs")
		}
		backupLBA = target.first + backup
	} else if backup > 0 && backup < reserved {
		backupLBA = target.first + backup
	}
	return &confined{Device: media, first: target.first, end: target.first + target.count, backup: backupLBA}, mbr, boot, target.first, target.count, nil
}

// bootSectorsMatch checks the primary and backup FAT32 boot sectors for equality.
// When allowDirtyByte is set, only Microsoft FAT32 / Linux vfat BS_Reserved1
// dirty/IO-error flag bits (0x01 and 0x02 at byte 65) may differ on the primary sector.
func bootSectorsMatch(primary, backup []byte, allowDirtyByte bool) bool {
	if len(primary) != block.SectorSize || len(backup) != block.SectorSize {
		return false
	}
	if !allowDirtyByte {
		return bytes.Equal(primary, backup)
	}
	return bytes.Equal(primary[:65], backup[:65]) &&
		bytes.Equal(primary[66:], backup[66:]) &&
		(primary[65]&^0x03) == (backup[65]&^0x03)
}

func checkReadableFile(ctx context.Context, v *fat.Volume, name string) error {
	f, err := v.Open(name)
	if err != nil {
		return err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return err
	}
	if info.IsDir() || info.Size() <= 0 {
		return fmt.Errorf("storage policy: protected %s must be a non-empty file", name)
	}
	_, err = io.Copy(io.Discard, contextReader{ctx: ctx, source: f})
	return err
}

func partition(media Device, p Plan) (*confined, []byte, []byte, error) {
	mbr := make([]byte, 512)
	if err := media.ReadSectors(0, mbr); err != nil {
		return nil, nil, nil, err
	}
	if mbr[510] != 0x55 || mbr[511] != 0xaa || fmt.Sprintf("%x", sha256.Sum256(mbr)) != p.MBRSHA256 {
		return nil, nil, nil, fmt.Errorf("storage policy: MBR differs")
	}
	var first, count uint64
	found := false
	for i := 0; i < 4; i++ {
		row := mbr[446+i*16 : 462+i*16]
		if bytes.Equal(row, make([]byte, 16)) {
			continue
		}
		if found || row[4] != 0x0c || row[0] != 0 && row[0] != 0x80 {
			return nil, nil, nil, fmt.Errorf("storage policy: exactly one FAT32 MBR partition required")
		}
		found = true
		first = uint64(binary.LittleEndian.Uint32(row[8:]))
		count = uint64(binary.LittleEndian.Uint32(row[12:]))
	}
	if first == 0 || count < 65536 || first >= p.Sectors || count > p.Sectors-first {
		return nil, nil, nil, fmt.Errorf("storage policy: partition outside card")
	}
	boot := make([]byte, 512)
	if err := media.ReadSectors(first, boot); err != nil {
		return nil, nil, nil, err
	}
	reserved := uint64(binary.LittleEndian.Uint16(boot[14:]))
	backup := uint64(binary.LittleEndian.Uint16(boot[50:]))
	if backup == 0 || backup >= reserved {
		return nil, nil, nil, fmt.Errorf("storage policy: missing bounded boot backup")
	}
	copyBoot := make([]byte, 512)
	if err := media.ReadSectors(first+backup, copyBoot); err != nil {
		return nil, nil, nil, err
	}
	if !bytes.Equal(boot, copyBoot) {
		return nil, nil, nil, fmt.Errorf("storage policy: boot backup differs")
	}
	return &confined{Device: media, first: first, end: first + count, backup: first + backup}, mbr, boot, nil
}

// Volume exposes the normal FAT API through partition-confined writes.
// Its owner must serialize SD access; Check is called only under an active lease.
type Volume struct {
	*fat.Volume
	device         Device
	mode           MountMode
	plan           Plan
	appliance      AppliancePolicy
	identity       sdhci.Identity
	sectors        uint64
	partFirst      uint64
	partCount      uint64
	mbr, boot      []byte
	mountMu        sync.RWMutex
	readOnlyMounts map[string]fs.FS
	writableMounts map[string]WritableMount
}

func Mount(ctx context.Context, media Device, p Plan) (*Volume, error) {
	if err := p.Validate(); err != nil {
		return nil, err
	}
	if ctx == nil || media == nil {
		return nil, fmt.Errorf("storage policy: owned inputs required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if media.Identity() != p.Identity() || media.SectorCount() != p.Sectors {
		return nil, fmt.Errorf("storage policy: card differs")
	}
	disk, mbr, boot, err := partition(media, p)
	if err != nil {
		return nil, err
	}
	fs, err := fat.Mount(&partitionView{confined: disk})
	if err != nil {
		return nil, err
	}
	v := &Volume{
		Volume:    fs,
		device:    media,
		mode:      ModePinned,
		plan:      p,
		identity:  p.Identity(),
		sectors:   p.Sectors,
		partFirst: disk.first,
		partCount: disk.end - disk.first,
		mbr:       mbr,
		boot:      boot,
	}
	if err = v.Check(ctx); err != nil {
		return nil, err
	}
	return v, nil
}

// MountAppliance mounts a FAT32 SD card without compile-time CID or MBR pins.
// Partition confinement, backup-boot verification, and same-card session checks remain active.
func MountAppliance(ctx context.Context, media Device, policy AppliancePolicy) (*Volume, error) {
	if err := policy.Validate(); err != nil {
		return nil, err
	}
	if ctx == nil || media == nil {
		return nil, fmt.Errorf("storage policy: owned inputs required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	sectors := media.SectorCount()
	minS, maxS := policy.effectiveBounds()
	if sectors < minS || sectors > maxS {
		return nil, fmt.Errorf("storage policy: card capacity %d outside [%d, %d]", sectors, minS, maxS)
	}
	id := media.Identity()
	if id.Sectors != 0 && id.Sectors != sectors {
		return nil, fmt.Errorf("storage policy: card sector count mismatch")
	}
	if policy.RequireCID && isZeroOrAllOnesCID(id.CID) {
		return nil, fmt.Errorf("storage policy: ambiguous card CID")
	}
	disk, mbr, boot, first, count, err := partitionAppliance(media, sectors, policy)
	if err != nil {
		return nil, err
	}
	fs, err := fat.Mount(&partitionView{confined: disk})
	if err != nil {
		return nil, err
	}
	v := &Volume{
		Volume:    fs,
		device:    media,
		mode:      ModeAppliance,
		appliance: policy,
		identity:  id,
		sectors:   sectors,
		partFirst: first,
		partCount: count,
		mbr:       mbr,
		boot:      boot,
	}
	if err = v.Check(ctx); err != nil {
		return nil, err
	}
	return v, nil
}

// Mode returns the mount authentication mode (pinned or appliance).
func (v *Volume) Mode() MountMode {
	if v == nil || v.mode == "" {
		return ModePinned
	}
	return v.mode
}

// CardIdentity returns the card identity captured when the volume was mounted.
func (v *Volume) CardIdentity() sdhci.Identity {
	if v == nil {
		return sdhci.Identity{}
	}
	return v.identity
}

// PartitionRange returns the confined FAT32 partition start LBA and sector count.
func (v *Volume) PartitionRange() (firstLBA, sectorCount uint64) {
	if v == nil {
		return 0, 0
	}
	return v.partFirst, v.partCount
}

// CardChanged reports whether media no longer matches the mounted card identity or capacity.
func (v *Volume) CardChanged(media Device) bool {
	if v == nil || media == nil {
		return true
	}
	return media.Identity() != v.identity || media.SectorCount() != v.sectors
}

// SetClock configures an optional UTC wall-clock source on the FAT32 root volume
// and any attached writable mounts that support SetClock.
func (v *Volume) SetClock(now func() time.Time) {
	if v == nil || v.Volume == nil {
		return
	}
	v.Volume.SetClock(now)
	v.mountMu.RLock()
	for _, m := range v.writableMounts {
		if setter, ok := m.(interface{ SetClock(func() time.Time) }); ok {
			setter.SetClock(now)
		}
	}
	v.mountMu.RUnlock()
}

// Flush flushes pending block writes to the underlying storage device and any
// attached writable mounts.
func (v *Volume) Flush() error {
	if v == nil || v.device == nil {
		return fmt.Errorf("storage policy: missing device")
	}
	err := v.device.Flush()
	v.mountMu.RLock()
	for _, m := range v.writableMounts {
		err = errors.Join(err, m.Flush())
	}
	v.mountMu.RUnlock()
	return err
}

// RefreshMBR re-reads the MBR on a ModeAppliance volume after an authorized
// data-partition update (such as expanding or creating FESDATA3), verifying that
// the card identity, FAT32 partition geometry, and boot sector are unchanged.
func (v *Volume) RefreshMBR(ctx context.Context) error {
	if v == nil || ctx == nil || v.device == nil || v.Volume == nil {
		return fmt.Errorf("storage policy: missing checked volume")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.mode != ModeAppliance {
		return fmt.Errorf("storage policy: MBR refresh only permitted in appliance mode")
	}
	if v.device.Identity() != v.identity || v.device.SectorCount() != v.sectors {
		return fmt.Errorf("storage policy: card changed")
	}
	_, mbr, boot, first, count, err := partitionAppliance(v.device, v.sectors, v.appliance)
	if err != nil {
		return err
	}
	if first != v.partFirst || count != v.partCount || !bytes.Equal(boot, v.boot) || !bytes.Equal(mbr[:446], v.mbr[:446]) {
		return fmt.Errorf("storage policy: FAT32 boot geometry changed during MBR refresh")
	}
	v.mbr = mbr
	return nil
}

// Check rechecks boot metadata and protected recovery files without mutation.
func (v *Volume) Check(ctx context.Context) error {
	if v == nil || ctx == nil || v.device == nil || v.Volume == nil {
		return fmt.Errorf("storage policy: missing checked volume")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if v.mode == ModeAppliance {
		if v.device.Identity() != v.identity || v.device.SectorCount() != v.sectors {
			return fmt.Errorf("storage policy: card changed")
		}
		_, mbr, boot, _, _, err := partitionAppliance(v.device, v.sectors, v.appliance)
		if err != nil {
			return err
		}
		if !bytes.Equal(mbr, v.mbr) || !bytes.Equal(boot, v.boot) {
			return fmt.Errorf("storage policy: boot metadata changed")
		}
		for _, name := range v.appliance.ProtectedFiles {
			if err := checkReadableFile(ctx, v.Volume, name); err != nil {
				return err
			}
		}
		return ctx.Err()
	}
	if v.device.Identity() != v.plan.Identity() {
		return fmt.Errorf("storage policy: card changed")
	}
	_, mbr, boot, err := partition(v.device, v.plan)
	if err != nil {
		return err
	}
	if !bytes.Equal(mbr, v.mbr) || !bytes.Equal(boot, v.boot) {
		return fmt.Errorf("storage policy: boot metadata changed")
	}
	for _, f := range []struct {
		name string
		size int
		hash string
	}{
		{"FES/RECOVERY.JSON", v.plan.RecoveryBytes, v.plan.RecoverySHA256},
		{"u-boot.itb", v.plan.FitBytes, v.plan.FitSHA256},
	} {
		data, err := readFile(ctx, v.Volume, f.name, f.size)
		if err != nil {
			return err
		}
		if len(data) != f.size || fmt.Sprintf("%x", sha256.Sum256(data)) != f.hash {
			return fmt.Errorf("storage policy: protected %s differs", f.name)
		}
	}
	return ctx.Err()
}

// Remount is for a completed same-card containment/resume boundary.
func (v *Volume) Remount(ctx context.Context) (*Volume, error) {
	if v == nil {
		return nil, fmt.Errorf("storage policy: missing original mount")
	}
	var (
		next *Volume
		err  error
	)
	if v.mode == ModeAppliance {
		next, err = MountAppliance(ctx, v.device, v.appliance)
	} else {
		next, err = Mount(ctx, v.device, v.plan)
	}
	if err != nil {
		return nil, err
	}
	if next.identity != v.identity || next.sectors != v.sectors ||
		!bytes.Equal(next.mbr, v.mbr) || !bytes.Equal(next.boot, v.boot) {
		return nil, fmt.Errorf("storage policy: remounted boot metadata differs")
	}
	v.copyMountsTo(next)
	return next, nil
}

func normalizePolicyPath(raw string) string {
	s := strings.ReplaceAll(raw, "\\", "/")
	clean := strings.TrimPrefix(path.Clean("/"+s), "/")
	if clean == "." {
		return ""
	}
	return strings.ToLower(clean)
}

func (v *Volume) checkWritePath(name string, blockAncestors, allowMountRoot bool) error {
	if v == nil || v.Volume == nil {
		return fmt.Errorf("storage policy: missing checked volume")
	}
	clean := normalizePolicyPath(name)
	checkList := func(entries []string) error {
		for _, entry := range entries {
			p := normalizePolicyPath(entry)
			if p == "" {
				continue
			}
			if clean == p || strings.HasPrefix(clean, p+"/") {
				return fmt.Errorf("%w: %s", ErrWriteProtected, name)
			}
			if blockAncestors && (clean == "" || strings.HasPrefix(p, clean+"/")) {
				return fmt.Errorf("%w: %s", ErrWriteProtected, name)
			}
		}
		return nil
	}
	if roPrefixes := v.readOnlyMountPrefixes(); len(roPrefixes) > 0 {
		if err := checkList(roPrefixes); err != nil {
			return err
		}
	}
	if !allowMountRoot && v.hasWritableMountCollision(clean, name) {
		return fmt.Errorf("%w: %s", ErrWriteProtected, name)
	}
	if v.mode != ModeAppliance || (len(v.appliance.WriteProtectedPaths) == 0 && len(v.appliance.ProtectedPrefixes) == 0) {
		return nil
	}
	if err := checkList(v.appliance.WriteProtectedPaths); err != nil {
		return err
	}
	return checkList(v.appliance.ProtectedPrefixes)
}

func (v *Volume) WriteFile(name string, data []byte) error {
	if err := v.checkWritePath(name, false, false); err != nil {
		return err
	}
	if sub, subPath, _, ok := v.routeWritableMount(name); ok {
		return sub.WriteFile(subPath, data)
	}
	return v.Volume.WriteFile(name, data)
}

func (v *Volume) CreateFile(ctx context.Context, name string, data []byte) error {
	if err := v.checkWritePath(name, false, false); err != nil {
		return err
	}
	if sub, subPath, _, ok := v.routeWritableMount(name); ok {
		return sub.CreateFile(ctx, subPath, data)
	}
	return v.Volume.CreateFile(ctx, name, data)
}

func (v *Volume) ReplaceFile(ctx context.Context, name string, data []byte) error {
	if err := v.checkWritePath(name, false, false); err != nil {
		return err
	}
	if sub, subPath, _, ok := v.routeWritableMount(name); ok {
		return sub.ReplaceFile(ctx, subPath, data)
	}
	return v.Volume.ReplaceFile(ctx, name, data)
}

// ReplaceFileChunks atomically replaces name from chunked byte slices without
// coalescing a single multi-MiB staging allocation in storagepolicy.
func (v *Volume) ReplaceFileChunks(ctx context.Context, name string, chunks [][]byte, total int) error {
	if err := v.checkWritePath(name, false, false); err != nil {
		return err
	}
	if sub, subPath, _, ok := v.routeWritableMount(name); ok {
		type chunkReplacer interface {
			ReplaceFileChunks(context.Context, string, [][]byte, int) error
		}
		if rc, ok := sub.(chunkReplacer); ok {
			return rc.ReplaceFileChunks(ctx, subPath, chunks, total)
		}
		if total < 0 {
			return fs.ErrInvalid
		}
		var sum int64
		for _, c := range chunks {
			sum += int64(len(c))
		}
		if sum != int64(total) {
			return fs.ErrInvalid
		}
		flat := make([]byte, total)
		off := 0
		for _, c := range chunks {
			for pos := 0; pos < len(c); pos += 64 << 10 {
				end := min(pos+(64<<10), len(c))
				off += copy(flat[off:], c[pos:end])
				runtime.Gosched()
			}
		}
		return sub.ReplaceFile(ctx, subPath, flat)
	}
	return v.Volume.ReplaceFileChunks(ctx, name, chunks, total)
}

func (v *Volume) RemoveFile(ctx context.Context, name string) error {
	if err := v.checkWritePath(name, false, false); err != nil {
		return err
	}
	if sub, subPath, _, ok := v.routeWritableMount(name); ok {
		return sub.RemoveFile(ctx, subPath)
	}
	return v.Volume.RemoveFile(ctx, name)
}

func (v *Volume) Mkdir(ctx context.Context, name string) error {
	if err := v.checkWritePath(name, false, false); err != nil {
		return err
	}
	if sub, subPath, _, ok := v.routeWritableMount(name); ok {
		return sub.Mkdir(ctx, subPath)
	}
	return v.Volume.Mkdir(ctx, name)
}

func (v *Volume) MkdirAll(ctx context.Context, name string) error {
	if err := v.checkWritePath(name, false, true); err != nil {
		return err
	}
	if sub, subPath, prefix, ok := v.routeWritableMount(name); ok {
		if subPath == "." {
			return nil
		}
		if !strings.HasPrefix(name, prefix+"/") {
			return fmt.Errorf("%w: %s", ErrWriteProtected, name)
		}
		return sub.MkdirAll(ctx, subPath)
	}
	if v.hasWritableMountCollision(normalizePolicyPath(name), name) {
		return fmt.Errorf("%w: %s", ErrWriteProtected, name)
	}
	return v.Volume.MkdirAll(ctx, name)
}

func (v *Volume) RemoveDir(ctx context.Context, name string) error {
	if err := v.checkWritePath(name, true, false); err != nil {
		return err
	}
	if sub, subPath, _, ok := v.routeWritableMount(name); ok {
		return sub.RemoveDir(ctx, subPath)
	}
	return v.Volume.RemoveDir(ctx, name)
}

func (v *Volume) Rename(ctx context.Context, oldName, newName string) error {
	if err := v.checkWritePath(oldName, true, false); err != nil {
		return err
	}
	if err := v.checkWritePath(newName, true, false); err != nil {
		return err
	}
	oldSubMount, oldSub, oldPrefix, oldOK := v.routeWritableMount(oldName)
	_, newSub, newPrefix, newOK := v.routeWritableMount(newName)
	if oldOK || newOK {
		if oldOK != newOK || oldPrefix != newPrefix {
			return &fs.PathError{Op: "rename", Path: oldName, Err: fs.ErrInvalid}
		}
		return oldSubMount.Rename(ctx, oldSub, newSub)
	}
	return v.Volume.Rename(ctx, oldName, newName)
}

// OpenWriteStream opens name on an attached writable mount for chunked
// streaming writes without buffering large payloads in memory.
func (v *Volume) OpenWriteStream(ctx context.Context, name string) (StreamWriteFile, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	if err := v.checkWritePath(name, false, false); err != nil {
		return nil, err
	}
	sub, subPath, _, ok := v.routeWritableMount(name)
	if !ok {
		return nil, errors.ErrUnsupported
	}
	opener, ok := sub.(interface {
		OpenWriteStream(string) (io.WriteCloser, error)
	})
	if !ok {
		return nil, errors.ErrUnsupported
	}
	f, err := opener.OpenWriteStream(subPath)
	if err != nil {
		return nil, err
	}
	return &streamWriteWrapper{file: f, mount: sub}, nil
}

// FreeBytes returns the free space reported for the filesystem owning name.
func (v *Volume) FreeBytes(ctx context.Context, name string) (uint64, bool) {
	if v == nil || v.Volume == nil {
		return 0, false
	}
	if sub, _, _, ok := v.routeWritableMount(name); ok {
		if fb, hasFB := sub.(interface{ FreeBytes() uint64 }); hasFB {
			return fb.FreeBytes(), true
		}
		return 0, false
	}
	if _, _, _, ok := v.routeMount(name); ok {
		return 0, false
	}
	if ctx == nil {
		ctx = context.Background()
	}
	st, err := v.Volume.StatFS(ctx)
	if err != nil {
		return 0, false
	}
	return st.FreeBytes, true
}
