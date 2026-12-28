//go:build linux

package storage

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDiscoverOnlyUSBFilesystemsAndInheritTransport(t *testing.T) {
	devices := []blockDevice{
		{Path: "/dev/mmcblk0", Transport: "mmc", Children: []blockDevice{{Path: "/dev/mmcblk0p1", UUID: "kit-boot", FSType: "vfat"}}},
		{Path: "/dev/sda", Transport: "sata", UUID: "host", FSType: "ext4"},
		{Path: "/dev/sdb", Transport: "usb", Children: []blockDevice{{Path: "/dev/sdb1", UUID: "games", FSType: "exfat"}, {Path: "/dev/sdb2", UUID: "swap", FSType: "swap"}}},
	}
	found := collectUSB(devices, false)
	if len(found) != 1 || found[0].UUID != "games" {
		t.Fatalf("discovered internal or unusable volumes: %+v", found)
	}
}

func TestParseMountInfoRetainsCurrentDeviceIdentity(t *testing.T) {
	data := "36 25 8:17 / /run/fogcast/drives/usb\\040games rw,relatime - ext4 /dev/sda1 rw\n"
	got := parseMountInfo(data, "/run/fogcast/drives/usb games")
	if got.Source != "/dev/sda1" || got.MajorMinor != "8:17" || got.FSType != "ext4" {
		t.Fatalf("mount identity %+v", got)
	}
	device := blockDevice{Path: "/dev/sda1", FSType: "ext4", MajorMinor: "8:17"}
	if mountMatchesDevice(got, blockDevice{Path: device.Path, FSType: device.FSType, MajorMinor: "8:33"}) {
		t.Fatal("replugged device with a new block identity reused its stale mount")
	}
	if !mountMatchesDevice(got, device) {
		t.Fatal("mount did not match its current block identity")
	}
	if got := parseMountInfo(data, "/run/fogcast/drives/other"); got.Source != "" || got.MajorMinor != "" {
		t.Fatalf("matched unrelated mount %+v", got)
	}
}

func TestNTFSFUSEMountMatchesResolvedCurrentDevicePath(t *testing.T) {
	dir := t.TempDir()
	devicePath := filepath.Join(dir, "sda1")
	otherDevicePath := filepath.Join(dir, "sdb1")
	if err := os.WriteFile(devicePath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(otherDevicePath, nil, 0600); err != nil {
		t.Fatal(err)
	}
	byUUIDPath := filepath.Join(dir, "by-uuid")
	if err := os.Symlink(devicePath, byUUIDPath); err != nil {
		t.Fatal(err)
	}
	device := blockDevice{Path: devicePath, FSType: "ntfs", MajorMinor: "8:1"}
	fuseMount := mountedVolume{Source: byUUIDPath, MajorMinor: "0:54", FSType: "fuseblk"}
	if !mountMatchesDevice(fuseMount, device) {
		t.Fatal("NTFS FUSE mount from the current resolved block device was rejected")
	}
	fuseMount.Source = otherDevicePath
	if mountMatchesDevice(fuseMount, device) {
		t.Fatal("NTFS FUSE mount from another block device was accepted")
	}
	fuseMount.Source = devicePath
	device.FSType = "exfat"
	if mountMatchesDevice(fuseMount, device) {
		t.Fatal("non-NTFS FUSE mount was accepted by source-path matching")
	}
	device.FSType = "ntfs"
	fuseMount.FSType = "ext4"
	if mountMatchesDevice(fuseMount, device) {
		t.Fatal("kernel filesystem mount bypassed its block identity check")
	}
}

func TestMountCommandAsksFATForUTF8Names(t *testing.T) {
	for _, tc := range []struct {
		filesystem, command, want string
	}{
		{"vfat", "mount", "-t vfat -o ro,nosuid,nodev,noexec,utf8 /dev/sda1 /mnt/x"},
		{"exfat", "mount", "-t exfat -o ro,nosuid,nodev,noexec /dev/sda1 /mnt/x"},
		{"ext3", "mount", "-t ext4 -o ro,nosuid,nodev,noexec /dev/sda1 /mnt/x"},
		{"ntfs", "ntfs-3g", "-o ro,nosuid,nodev,noexec /dev/sda1 /mnt/x"},
	} {
		command, args := mountCommand(tc.filesystem, "/dev/sda1", "/mnt/x")
		if command != tc.command || strings.Join(args, " ") != tc.want {
			t.Errorf("%s: got %s %v, want %s %s", tc.filesystem, command, args, tc.command, tc.want)
		}
	}
}

func TestFormatsTheKernelCantReadNeedANewerCard(t *testing.T) {
	proc := "nodev\tsysfs\nnodev\tproc\n\text4\n\tvfat\nnodev\tfuse\n"
	if !kernelHasFilesystem(proc, "vfat") || !kernelHasFilesystem(proc, "ext4") {
		t.Fatal("listed filesystems not found")
	}
	if kernelHasFilesystem(proc, "exfat") {
		t.Fatal("exfat found in a list without it")
	}
	if !lacksKernelDriver(proc, "exfat") || lacksKernelDriver(proc, "vfat") || lacksKernelDriver(proc, "ext3") {
		t.Fatal("kernel driver check wrong for exfat, vfat or ext3")
	}
	if lacksKernelDriver(proc, "ntfs") {
		t.Fatal("a failed ntfs-3g mount blamed on the kernel")
	}
	if err := formatSupported("ntfs", false, true); err == nil || !strings.Contains(err.Error(), "NTFS") || !strings.Contains(err.Error(), "newer SD card") {
		t.Fatalf("ntfs without FUSE: %v", err)
	}
	if err := formatSupported("ntfs", true, false); err == nil {
		t.Fatal("ntfs without ntfs-3g allowed")
	}
	if err := formatSupported("ntfs", true, true); err != nil {
		t.Fatalf("ntfs with FUSE and ntfs-3g: %v", err)
	}
	if err := formatSupported("exfat", false, false); err != nil {
		t.Fatalf("exfat refused before trying: %v", err)
	}
	if err := needsNewerCard("exfat"); !strings.Contains(err.Error(), "exFAT") {
		t.Fatalf("exfat message: %v", err)
	}
}
