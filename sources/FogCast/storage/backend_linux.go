//go:build linux

package storage

import (
	"context"
	"encoding/json"
	"errors"
	"github.com/fes-system/fes/sources/software/appliance/blockprobe"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
)

const nonblock = syscall.O_NONBLOCK

type systemBackend struct{}

var mountMu sync.Mutex

type blockDevice struct {
	Path       string        `json:"path"`
	Transport  string        `json:"tran"`
	UUID       string        `json:"uuid"`
	Label      string        `json:"label"`
	FSType     string        `json:"fstype"`
	Mountpoint string        `json:"mountpoint"`
	MajorMinor string        `json:"maj:min"`
	Children   []blockDevice `json:"children"`
}

func usbDevices(ctx context.Context) ([]blockDevice, error) {
	names, err := blockprobe.Usable("/sys/class/block")
	if err != nil {
		return nil, err
	}
	args := []string{"--json", "--paths", "--nodeps", "--output", "PATH,UUID,LABEL,FSTYPE,MOUNTPOINT,MAJ:MIN"}
	for _, name := range names {
		path, err := filepath.EvalSymlinks(filepath.Join("/sys/class/block", name))
		if err == nil && strings.Contains(path, "/usb") {
			args = append(args, filepath.Join("/dev", name))
		}
	}
	if len(args) == 5 {
		return []blockDevice{}, nil
	}
	body, err := exec.CommandContext(ctx, "lsblk", args...).Output()
	if err != nil {
		return nil, errors.New("USB discovery needs lsblk and permission to read block devices")
	}
	var all struct {
		Devices []blockDevice `json:"blockdevices"`
	}
	if err = json.Unmarshal(body, &all); err != nil {
		return nil, err
	}
	return collectUSB(all.Devices, true), nil
}

func collectUSB(devices []blockDevice, usb bool) []blockDevice {
	var out []blockDevice
	for _, d := range devices {
		external := usb || d.Transport == "usb"
		if external && d.UUID != "" && d.FSType != "" && d.FSType != "swap" && d.FSType != "crypto_LUKS" {
			out = append(out, d)
		}
		out = append(out, collectUSB(d.Children, external)...)
	}
	return out
}

func (systemBackend) Discover(ctx context.Context) ([]Drive, error) {
	devices, err := usbDevices(ctx)
	if err != nil {
		return nil, err
	}
	drives := []Drive{}
	for _, d := range devices {
		label := d.Label
		if label == "" {
			label = filepath.Base(d.Path) + " · " + d.FSType
		}
		drives = append(drives, Drive{Kind: "usb", Source: d.UUID, Label: label})
	}
	return drives, nil
}

type mountedVolume struct {
	Source     string
	MajorMinor string
	FSType     string
}

func unescapeMountField(value string) string {
	return strings.NewReplacer("\\040", " ", "\\011", "\\t", "\\012", "\\n", "\\134", "\\\\").Replace(value)
}

func parseMountInfo(data, target string) mountedVolume {
	for _, line := range strings.Split(data, "\n") {
		separator := strings.Index(line, " - ")
		if separator < 0 {
			continue
		}
		mount := strings.Fields(line[:separator])
		filesystem := strings.Fields(line[separator+3:])
		if len(mount) < 5 || len(filesystem) < 2 || unescapeMountField(mount[4]) != target {
			continue
		}
		return mountedVolume{
			Source: unescapeMountField(filesystem[1]), MajorMinor: mount[2], FSType: filesystem[0],
		}
	}
	return mountedVolume{}
}

func mountedAt(target string) (mountedVolume, error) {
	data, err := os.ReadFile("/proc/self/mountinfo")
	if err != nil {
		return mountedVolume{}, err
	}
	return parseMountInfo(string(data), filepath.Clean(target)), nil
}

func sameResolvedDevicePath(source, devicePath string) bool {
	if !filepath.IsAbs(source) || !filepath.IsAbs(devicePath) {
		return false
	}
	sourcePath, sourceErr := filepath.EvalSymlinks(source)
	resolvedDevicePath, deviceErr := filepath.EvalSymlinks(devicePath)
	return sourceErr == nil && deviceErr == nil && filepath.Clean(sourcePath) == filepath.Clean(resolvedDevicePath)
}

func mountMatchesDevice(mounted mountedVolume, device blockDevice) bool {
	if mounted.Source == "" {
		return false
	}
	if mounted.MajorMinor != "" && mounted.MajorMinor == device.MajorMinor {
		return true
	}
	// ntfs-3g uses a FUSE device, so mountinfo reports the FUSE device's
	// major:minor instead of the backing block device's identity.
	return device.FSType == "ntfs" && strings.HasPrefix(mounted.FSType, "fuse") &&
		sameResolvedDevicePath(mounted.Source, device.Path)
}

func (systemBackend) Mount(ctx context.Context, d Drive, target string) (string, error) {
	mountMu.Lock()
	defer mountMu.Unlock()
	if d.Kind != "usb" {
		return "", errors.New("only USB volumes use operating system mounts")
	}

	devices, err := usbDevices(ctx)
	if err != nil {
		return "", err
	}
	matches := []blockDevice{}
	for _, device := range devices {
		if device.UUID == d.Source {
			matches = append(matches, device)
		}
	}
	if len(matches) != 1 {
		return "", errors.New("USB drive is disconnected or its UUID is ambiguous")
	}
	device := matches[0]
	if device.MajorMinor == "" {
		return "", errors.New("USB discovery did not identify the current block device")
	}
	source, filesystem := device.Path, device.FSType

	if device.Mountpoint != "" {
		mounted, err := mountedAt(device.Mountpoint)
		if err != nil {
			return "", err
		}
		if mountMatchesDevice(mounted, device) {
			return device.Mountpoint, nil
		}
		if filepath.Clean(device.Mountpoint) != filepath.Clean(target) || mounted.Source != "" && mounted.Source != source {
			return "", errors.New("USB mount identity changed; unmount the old volume and refresh")
		}
	}

	mounted, err := mountedAt(target)
	if err != nil {
		return "", err
	}
	if mountMatchesDevice(mounted, device) {
		return target, nil
	}
	if mounted.Source != "" {
		if mounted.Source != source {
			return "", errors.New("drive mount point is in use by another volume")
		}
		if err = exec.CommandContext(ctx, "umount", target).Run(); err != nil {
			return "", errors.New("stale USB mount could not be unmounted")
		}
	}

	if os.Geteuid() != 0 {
		err = exec.CommandContext(ctx, "udisksctl", "mount", "--no-user-interaction", "--block-device", source, "--options", "ro,nosuid,nodev,noexec").Run()
		if err != nil {
			return "", errors.New("USB mounting needs desktop device permission; mount the drive on the host and refresh")
		}
		devices, err := usbDevices(ctx)
		if err != nil {
			return "", err
		}
		for _, device := range devices {
			if device.UUID == d.Source && device.Mountpoint != "" {
				mounted, err := mountedAt(device.Mountpoint)
				if err == nil && mountMatchesDevice(mounted, device) {
					return device.Mountpoint, nil
				}
			}
		}
		return "", errors.New("USB drive has no mount point")
	}

	if err = os.MkdirAll(target, 0700); err != nil {
		return "", errors.New("cannot create USB mount point; use an already mounted volume or run the kit service as root")
	}
	if err = formatSupported(filesystem, fuseDevicePresent(), hasCommand("ntfs-3g")); err != nil {
		return "", err
	}
	command, args := mountCommand(filesystem, source, target)
	err = exec.CommandContext(ctx, command, args...).Run()
	if err != nil {
		if known, readErr := os.ReadFile("/proc/filesystems"); readErr == nil && lacksKernelDriver(string(known), filesystem) {
			return "", needsNewerCard(filesystem)
		}
		return "", errors.New("could not mount USB drive; check filesystem support and mount permissions")
	}
	mounted, err = mountedAt(target)
	if err != nil {
		return "", err
	}
	if !mountMatchesDevice(mounted, device) {
		return "", errors.New("mounted volume does not match selected drive")
	}
	return target, nil
}

// mountCommand is the read-only mount of one USB volume. FAT keeps its file
// names in UTF-16, and the kernel turns them into iso8859-1 unless told
// otherwise, so accented and Japanese names need utf8. exFAT and NTFS
// (ntfs-3g) give UTF-8 names already.
func mountCommand(filesystem, source, target string) (string, []string) {
	options := "ro,nosuid,nodev,noexec"
	if filesystem == "ntfs" {
		return "ntfs-3g", []string{"-o", options, source, target}
	}
	if filesystem == "vfat" {
		options += ",utf8"
	}
	return "mount", []string{"-t", kernelFilesystem(filesystem), "-o", options, source, target}
}

// kernelFilesystem names the kernel driver for a format lsblk reports. The
// ext4 driver also reads ext2/ext3; those separate drivers are not built
// into the kit kernel.
func kernelFilesystem(filesystem string) string {
	if filesystem == "ext2" || filesystem == "ext3" {
		return "ext4"
	}
	return filesystem
}

// kernelHasFilesystem reports whether /proc/filesystems lists the driver.
func kernelHasFilesystem(procFilesystems, filesystem string) bool {
	for _, line := range strings.Split(procFilesystems, "\n") {
		fields := strings.Fields(line)
		if len(fields) > 0 && fields[len(fields)-1] == filesystem {
			return true
		}
	}
	return false
}

// lacksKernelDriver reports, after a failed mount, that the kernel has no
// driver for the format. mount loads a filesystem module itself, so a format
// still missing from /proc/filesystems is one this kernel can't read. NTFS
// goes through ntfs-3g in user space (formatSupported checks its FUSE
// dependency), so its failures are the drive's own.
func lacksKernelDriver(procFilesystems, filesystem string) bool {
	return filesystem != "ntfs" && !kernelHasFilesystem(procFilesystems, kernelFilesystem(filesystem))
}

// formatSupported refuses, before any mount, a format this kit can't read
// whatever the drive holds. NTFS goes through ntfs-3g, which needs FUSE.
func formatSupported(filesystem string, fuse, ntfs3g bool) error {
	if filesystem == "ntfs" && (!fuse || !ntfs3g) {
		return needsNewerCard(filesystem)
	}
	return nil
}

// needsNewerCard says that the drive's format needs a newer FES SD card.
// Kit software updates never change the kernel, so nothing short of a new
// card adds a filesystem.
func needsNewerCard(filesystem string) error {
	name := map[string]string{"exfat": "exFAT", "ntfs": "NTFS", "vfat": "FAT", "ext4": "ext4", "ext2": "ext2", "ext3": "ext3"}[filesystem]
	if name == "" {
		name = filesystem
	}
	return errors.New("this drive is formatted " + name + ", which this FES can't read yet; a newer SD card adds it, or format the drive as FAT32")
}

func fuseDevicePresent() bool {
	info, err := os.Stat("/dev/fuse")
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

func hasCommand(name string) bool {
	_, err := exec.LookPath(name)
	return err == nil
}
