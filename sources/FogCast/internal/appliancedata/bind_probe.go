package appliancedata

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/fes-system/fes/sources/software/appliance/blockprobe"
)

func gamesFallbackMarkerPath(libraryFATRoot string) string {
	return filepath.Join(filepath.Dir(libraryFATRoot), gamesFallbackMarker)
}

func gamesFallbackPending(libraryFATRoot string) (bool, error) {
	marker := gamesFallbackMarkerPath(libraryFATRoot)
	info, err := os.Lstat(marker)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if !info.Mode().IsRegular() {
		return false, fmt.Errorf("games fallback marker is not a regular file: %s", marker)
	}
	return true, nil
}

func markGamesFallbackWithSync(libraryFATRoot string, syncDir func(string) error) error {
	marker := gamesFallbackMarkerPath(libraryFATRoot)
	pending, err := gamesFallbackPending(libraryFATRoot)
	if err != nil {
		return err
	}
	if pending {
		return syncDir(filepath.Dir(marker))
	}
	if err := os.MkdirAll(filepath.Dir(marker), 0o755); err != nil {
		return err
	}
	if err := copyMarkerAtomically(strings.NewReader("pending\n"), marker); err != nil {
		return err
	}
	return syncDir(filepath.Dir(marker))
}

func clearGamesFallbackWithSync(libraryFATRoot string, syncDir func(string) error) error {
	marker := gamesFallbackMarkerPath(libraryFATRoot)
	if err := os.Remove(marker); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return syncDir(filepath.Dir(marker))
}

func validateConfig(cfg Config) error {
	for _, path := range []string{cfg.LibraryFATRoot, cfg.LibraryDataRoot} {
		if path != "" && !filepath.IsAbs(path) {
			return fmt.Errorf("library bind path must be absolute: %s", path)
		}
	}
	names := cfg.BindNames
	if len(names) == 0 {
		names = DefaultBindNames
	}
	seen := map[string]struct{}{}
	for _, name := range names {
		if name == "" || name != filepath.Base(name) || strings.Contains(name, "/") || name == "." || name == ".." {
			return fmt.Errorf("invalid bind name %q", name)
		}
		if _, blocked := forbiddenBindNames[name]; blocked {
			return fmt.Errorf("refusing to bind protected path %s", name)
		}
		if _, dup := seen[name]; dup {
			return fmt.Errorf("duplicate bind name %s", name)
		}
		seen[name] = struct{}{}
	}
	return nil
}

func applyDefaults(cfg Config) Config {
	if len(cfg.Devices) == 0 {
		cfg.Devices = []string{DefaultLabelDevice, DefaultMMCDevice}
	}
	if cfg.Label == "" {
		cfg.Label = DefaultLabel
	}
	if cfg.MountPoint == "" {
		cfg.MountPoint = DefaultMountPoint
	}
	if cfg.FATRoot == "" {
		cfg.FATRoot = DefaultFATRoot
	}
	if cfg.LibraryFATRoot == "" {
		cfg.LibraryFATRoot = DefaultLibraryFATRoot
	}
	if cfg.LibraryDataRoot == "" {
		cfg.LibraryDataRoot = filepath.Join(cfg.MountPoint, "games")
	}
	if len(cfg.BindNames) == 0 {
		cfg.BindNames = append([]string(nil), DefaultBindNames...)
	}
	if cfg.Mounter == nil {
		cfg.Mounter = platformMounter()
	}
	if cfg.DevicePresent == nil {
		cfg.DevicePresent = pathExists
	}
	if cfg.Probe == nil {
		cfg.Probe = productionProbe
	}
	if cfg.ReadLabel == nil {
		cfg.ReadLabel = readExt4Label
	}
	if cfg.Mounted == nil {
		cfg.Mounted = func(target string) bool { return mountpointBusy(cfg.MountInfo, target) }
	}
	if cfg.VerifyMounted == nil {
		cfg.VerifyMounted = func(source, target string) error {
			return verifyMountedVolume(source, target, cfg.MountInfo)
		}
	}
	if cfg.BindMatches == nil {
		cfg.BindMatches = sameBindSource
	}
	if cfg.EvaluateGate == nil {
		cfg.EvaluateGate = func() (Gate, error) {
			return ReadUpdateGate(GatePaths{
				Factory:     cfg.FactoryPath,
				MountInfo:   cfg.MountInfo,
				BootJSON:    cfg.BootJSON,
				BootIDPath:  cfg.BootIDPath,
				ReleaseRoot: cfg.ReleaseRoot,
			})
		}
	}
	return cfg
}

func productionProbe(path string) error {
	return blockprobe.RejectsDevice("/sys", path)
}

func findDevice(cfg Config) (string, bool) {
	device, ok, _ := findDeviceContext(context.Background(), cfg)
	return device, ok
}

func findDeviceContext(ctx context.Context, cfg Config) (string, bool, error) {
	if ctx == nil {
		return "", false, errors.New("missing device selection context")
	}
	if err := ctx.Err(); err != nil {
		return "", false, err
	}
	cfg = applyDefaults(cfg)
	for _, path := range cfg.Devices {
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		present := cfg.DevicePresent(path)
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		if !present {
			continue
		}
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		probeErr := cfg.Probe(path)
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		if errors.Is(probeErr, blockprobe.ErrSkip) {
			continue
		}
		if strings.HasSuffix(path, "/"+cfg.Label) {
			return path, true, nil
		}
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		label, readErr := cfg.ReadLabel(path)
		if err := ctx.Err(); err != nil {
			return "", false, err
		}
		if readErr == nil && label == cfg.Label {
			return path, true, nil
		}
	}
	return "", false, nil
}

func pathExists(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func ensureBindTarget(path string) error {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return os.MkdirAll(path, 0o700)
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSymlink != 0 || !info.IsDir() {
		return fmt.Errorf("bind target is not a real directory: %s", path)
	}
	return nil
}

func sameBindSource(source, target string) (bool, error) {
	sourceInfo, err := os.Lstat(source)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if sourceInfo.Mode()&os.ModeSymlink != 0 || !sourceInfo.IsDir() {
		return false, fmt.Errorf("bind source is not a real directory: %s", source)
	}
	targetInfo, err := os.Stat(target)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return os.SameFile(sourceInfo, targetInfo), nil
}

func mountpointBusy(mountInfo, target string) bool {
	if mountInfo == "" || target == "" {
		return false
	}
	data, err := os.ReadFile(mountInfo)
	if err != nil {
		return false
	}
	target = filepath.Clean(target)
	for _, line := range strings.Split(string(data), "\n") {
		fields := strings.Fields(line)
		if len(fields) > 4 && filepath.Clean(unescapeMount(fields[4])) == target {
			return true
		}
	}
	return false
}

func unescapeMount(value string) string {
	return strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`).Replace(value)
}
