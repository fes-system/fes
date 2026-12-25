package appliancedata

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fes-system/fes/sources/software/appliance/blockprobe"
)

// ErrVolumeDamaged marks a FESDATA3 volume the kernel refuses to mount.
var ErrVolumeDamaged = errors.New("data partition is damaged")

// Damaged reports whether err says that the data partition itself cannot be
// read or written. A wrong hash, identity, owner or mode is not damage.
func Damaged(err error) bool {
	return errors.Is(err, ErrVolumeDamaged) || blockprobe.MediaFault(err)
}

func detached(marker string) bool {
	if marker == "" {
		return false
	}
	_, err := os.Lstat(marker)
	return err == nil
}

// Detach removes the binds from FESDATA3 and unmounts it, so that nothing
// writes to a damaged volume. The kit then uses the FAT directories, as it does
// without a data partition. It runs before any kit software is started, and its
// marker keeps the agent from mounting the volume again.
func Detach(cfg Config) error {
	if err := validateConfig(cfg); err != nil {
		return err
	}
	cfg = applyDefaults(cfg)
	if cfg.DamagedMarker != "" {
		if err := os.WriteFile(cfg.DamagedMarker, nil, 0o600); err != nil {
			return fmt.Errorf("mark the data partition as damaged: %w", err)
		}
	}
	if !cfg.Mounted(cfg.MountPoint) {
		return nil
	}
	targets := []string{cfg.LibraryFATRoot}
	for _, name := range cfg.BindNames {
		targets = append(targets, filepath.Join(cfg.FATRoot, name))
	}
	for _, target := range targets {
		if !cfg.Mounted(target) {
			continue
		}
		if err := cfg.Mounter.Unbind(cfg.MountPoint, target); err != nil {
			return fmt.Errorf("release %s from the data partition: %w", target, err)
		}
	}
	if err := cfg.Mounter.UnmountVolume(cfg.MountPoint); err != nil {
		return fmt.Errorf("unmount the data partition: %w", err)
	}
	// Without the marker the next start copies no games added meanwhile. That
	// must not keep the kit from starting now.
	if err := markGamesFallbackWithSync(cfg.LibraryFATRoot, syncDirectory); err != nil {
		fmt.Fprintf(os.Stderr, "record game fallback marker: %v\n", err)
	}
	return nil
}
