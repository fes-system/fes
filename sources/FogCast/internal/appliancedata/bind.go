// Package appliancedata bind-mounts FogCast mutable directories and the game
// library from the leftover-capacity FESDATA3 partition when it exists.
//
// The assembler still ships the fixed 1 GiB FAT plus A2 layout. Creating p3
// is a host-side live-card mutation. This package never grows FAT, never
// moves A2, never formats a partition, and never touches releases,
// credentials, or known-good images.
package appliancedata

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"syscall"

	"github.com/fes-system/fes/sources/software/appliance/store"
)

const (
	DefaultLabel           = "FESDATA3"
	DefaultLabelDevice     = "/dev/disk/by-label/" + DefaultLabel
	DefaultMMCDevice       = "/dev/mmcblk0p3"
	DefaultMountPoint      = "/run/fogcast/fesdata3"
	DefaultDamagedMarker   = "/run/fogcast/fesdata3.damaged"
	DefaultFATRoot         = "/media/fat/fogcast"
	DefaultLibraryFATRoot  = "/media/fat/games"
	DefaultLibraryDataRoot = DefaultMountPoint + "/games"
	SkipAbsent             = "absent"
	SkipTrial              = "trial"
	SkipPending            = "pending"
	SkipCorrupt            = "corrupt"
	SkipUpdate             = "update-status"
	SkipDamaged            = "damaged"
)

// gamesMigrationMarker is stored at the p3 root, outside the bound game tree.
const gamesMigrationMarker = ".fes-games-migrated-v1"

// gamesFallbackMarker is stored beside the FAT game tree while p3 is
// unavailable, its bind is gated, a game-tree repair/bind fails, or a completed
// migration's p3 game tree is being restored. It lets the next successful bind
// copy missing game files from FAT and retry interrupted repairs without
// repeating migration on normal startup.
const gamesFallbackMarker = ".fes-games-fallback-v1"

// DefaultBindNames are the FogCast trees that live on p3 after a successful
// bind. The game library tree is mounted separately from /media/fat/games.
// Releases, agent.toml, launcher.json and target-id stay on FAT.
//
// disk-images and soundfonts belong here with core-data: a staged drive or
// SoundFont is bulk data (pc386 hard-disk images run to 128 MiB, GM SoundFonts
// to tens or hundreds of MiB). Left on FAT they crowd out /fogcast/releases,
// which has no other home, until no image can be staged at all. They are also
// reconstructible -- the host re-stages whenever the probe endpoint reports a
// digest absent -- so unlike the game tree they need no FAT fallback.
var DefaultBindNames = []string{"cache", "saves", "core-data", "launcher-cache", "evidence", "disk-images", "soundfonts"}

var forbiddenBindNames = map[string]struct{}{
	"releases":      {},
	"agent.toml":    {},
	"launcher.json": {},
	"target-id":     {},
	"known-good":    {},
}

// Gate is the /v1/update subset that must stay clear before bind.
type Gate struct {
	Trial   bool
	Pending bool
	Corrupt bool
}

func (g Gate) Blocked() (string, bool) {
	if g.Corrupt {
		return SkipCorrupt, true
	}
	if g.Trial {
		return SkipTrial, true
	}
	if g.Pending {
		return SkipPending, true
	}
	return "", false
}

// Result records whether p3 was used. Skipped is a stable reason when bind
// was refused or the partition is absent.
type Result struct {
	Device  string
	Bound   []string
	Skipped string
}

// Mounter is the Linux mount/bind surface. Tests substitute a recorder.
type Mounter interface {
	MountVolume(source, target string) error
	Bind(source, target string) error
	Unbind(volumeRoot, target string) error
	UnmountVolume(target string) error
}

// Config locates p3, FAT trees, and the update gate. Zero DevicePresent,
// ReadLabel, Mounted, or EvaluateGate values use the production defaults.
type Config struct {
	Devices         []string
	Label           string
	MountPoint      string
	FATRoot         string
	LibraryFATRoot  string
	LibraryDataRoot string
	BindNames       []string
	MountInfo       string
	FactoryPath     string
	BootJSON        string
	BootIDPath      string
	ReleaseRoot     string
	EvaluateGate    func() (Gate, error)
	DevicePresent   func(string) bool
	// Probe refuses a candidate before it is opened. Nil uses the sysfs check
	// that skips optical devices and disks with no usable media.
	Probe     func(string) error
	ReadLabel func(string) (string, error)
	Mounted   func(string) bool
	// VerifyMounted proves that an existing or newly created mount is the
	// selected writable ext4 FESDATA3 volume. Mountpoint presence alone is not
	// enough: /run is tmpfs, and an unrelated or read-only mount must not be
	// treated as durable appliance data.
	VerifyMounted func(source, target string) error
	BindMatches   func(source, target string) (bool, error)
	Mounter       Mounter
	// DamagedMarker is written by Detach. While it exists nothing mounts the
	// data partition. It is on tmpfs, so the next start of the kit tries again.
	DamagedMarker string
}

func ProductionConfig() Config {
	return Config{
		Devices:         []string{DefaultLabelDevice, DefaultMMCDevice},
		Label:           DefaultLabel,
		MountPoint:      DefaultMountPoint,
		FATRoot:         DefaultFATRoot,
		LibraryFATRoot:  DefaultLibraryFATRoot,
		LibraryDataRoot: DefaultLibraryDataRoot,
		BindNames:       append([]string(nil), DefaultBindNames...),
		MountInfo:       "/proc/self/mountinfo",
		FactoryPath:     "/.fes-bootstrap/etc/fes/factory.json",
		BootJSON:        filepath.Join(appliance.DefaultRoot, "boot.json"),
		BootIDPath:      "/proc/sys/kernel/random/boot_id",
		ReleaseRoot:     appliance.DefaultRoot,
		Mounter:         platformMounter(),
		DamagedMarker:   DefaultDamagedMarker,
		EvaluateGate:    ReadProductionUpdateGate,
	}
}

// SelectedDevice is the block device Prepare would mount. It uses the same
// candidate order and label rule as Prepare and does not mount or format.
// A path ending in the volume label is accepted when present, so a labelled
// USB partition matches /dev/disk/by-label/FESDATA3. Any other candidate must
// carry that ext4 label. The second result is false when no candidate is present.
func SelectedDevice(cfg Config) (string, bool) {
	cfg = applyDefaults(cfg)
	return findDevice(cfg)
}

// Prepare bind-mounts p3 over the mutable FogCast directories when FESDATA3
// exists and /v1/update is not trial, pending, or corrupt. Missing p3 is a
// no-op. A blocked or unreadable update status refuses the bind without
// mutating mounts.
// Mount prepares only the ext4 mount. It never copies or bind-mounts mutable
// application data, and obeys the same trial/pending/corruption gate as Prepare.
func Mount(cfg Config) (Result, error) {
	if err := validateConfig(cfg); err != nil {
		return Result{}, err
	}
	cfg = applyDefaults(cfg)
	if detached(cfg.DamagedMarker) {
		return Result{Skipped: SkipDamaged}, nil
	}
	device, ok := findDevice(cfg)
	if !ok {
		return Result{Skipped: SkipAbsent}, nil
	}
	gate, err := cfg.EvaluateGate()
	if err != nil {
		return Result{Device: device, Skipped: SkipUpdate}, fmt.Errorf("refusing fesdata3 bind: %w", err)
	}
	if reason, blocked := gate.Blocked(); blocked {
		return Result{Device: device, Skipped: reason}, nil
	}
	if err := os.MkdirAll(cfg.MountPoint, 0o755); err != nil {
		return Result{Device: device}, err
	}
	if cfg.Mounted(cfg.MountPoint) {
		if err := cfg.VerifyMounted(device, cfg.MountPoint); err != nil {
			return Result{Device: device}, fmt.Errorf("verify existing FESDATA3 mount: %w", err)
		}
	} else {
		if err := cfg.Mounter.MountVolume(device, cfg.MountPoint); err != nil {
			if errors.Is(err, syscall.EINVAL) {
				// The label is there, but the kernel does not accept the rest.
				err = fmt.Errorf("%w: %w", ErrVolumeDamaged, err)
			}
			return Result{Device: device}, err
		}
		if err := cfg.VerifyMounted(device, cfg.MountPoint); err != nil {
			return Result{Device: device}, fmt.Errorf("verify new FESDATA3 mount: %w", err)
		}
	}
	return Result{Device: device}, nil
}

func Prepare(cfg Config) (Result, error) {
	return prepareWithSync(cfg, syncDirectory)
}

func prepareWithSync(cfg Config, syncDir func(string) error) (Result, error) {
	mounted, err := Mount(cfg)
	cfg = applyDefaults(cfg)
	if mounted.Skipped != "" {
		if markErr := markGamesFallbackWithSync(cfg.LibraryFATRoot, syncDir); markErr != nil {
			err = errors.Join(err, markErr)
		}
		return mounted, err
	}
	if err != nil {
		// The device was found, but the ext4 mount could not be prepared. FAT
		// remains the usable game store, so preserve a retry marker for the
		// next startup just as we do when the partition is absent or gated.
		if mounted.Device != "" {
			err = errors.Join(err, markGamesFallbackWithSync(cfg.LibraryFATRoot, syncDir))
		}
		return mounted, err
	}
	device := mounted.Device

	var result Result
	result.Device = device
	var bindErr error
	for _, name := range cfg.BindNames {
		fatPath := filepath.Join(cfg.FATRoot, name)
		dataPath := filepath.Join(cfg.MountPoint, name)
		if cfg.Mounted(fatPath) {
			result.Bound = append(result.Bound, name)
			continue
		}
		if err := os.MkdirAll(dataPath, 0o700); err != nil {
			bindErr = errors.Join(bindErr, err)
			continue
		}
		if err := copyMissing(fatPath, dataPath); err != nil {
			bindErr = errors.Join(bindErr, err)
			continue
		}
		if err := ensureBindTarget(fatPath); err != nil {
			bindErr = errors.Join(bindErr, err)
			continue
		}
		if err := cfg.Mounter.Bind(dataPath, fatPath); err != nil {
			bindErr = errors.Join(bindErr, err)
			continue
		}
		result.Bound = append(result.Bound, name)
	}
	bindGames := true
	repairGames := false
	if cfg.Mounted(cfg.LibraryFATRoot) {
		matches, err := cfg.BindMatches(cfg.LibraryDataRoot, cfg.LibraryFATRoot)
		if err != nil {
			bindErr = errors.Join(bindErr, fmt.Errorf("verify game library bind: %w", err))
			bindGames = false
		} else if matches {
			result.Bound = append(result.Bound, "games")
			bindGames = false
		} else {
			// Record the repair before removing the stale bind. If startup stops
			// after unbind, or a prior marker publication was not durable, the
			// next startup must still know to reconcile the p3 game tree against
			// FAT. markGamesFallback also syncs an already visible marker.
			if err := markGamesFallbackWithSync(cfg.LibraryFATRoot, syncDir); err != nil {
				bindErr = errors.Join(bindErr, fmt.Errorf("record game fallback marker before removing stale bind: %w", err))
				bindGames = false
			}
			if bindGames {
				if err := cfg.Mounter.Unbind(cfg.MountPoint, cfg.LibraryFATRoot); err != nil {
					bindErr = errors.Join(bindErr, fmt.Errorf("remove stale game library bind: %w", err))
					bindGames = false
				} else {
					repairGames = true
				}
			}
		}
	}
	if bindGames {
		marker := filepath.Join(cfg.MountPoint, gamesMigrationMarker)
		fallbackPending, err := gamesFallbackPending(cfg.LibraryFATRoot)
		if err != nil {
			bindErr = errors.Join(bindErr, err)
		} else {
			if repairGames && !fallbackPending {
				if err := markGamesFallbackWithSync(cfg.LibraryFATRoot, syncDir); err != nil {
					bindErr = errors.Join(bindErr, err)
					bindGames = false
				} else {
					fallbackPending = true
				}
			} else if fallbackPending && !repairGames {
				// The marker may have been published before an earlier directory
				// sync failed. Make it durable before using it to authorize repair.
				if err := markGamesFallbackWithSync(cfg.LibraryFATRoot, syncDir); err != nil {
					bindErr = errors.Join(bindErr, err)
					bindGames = false
				}
			}
			if !bindGames {
				return result, bindErr
			}
			var gameErr error
			if err := validateGameDestination(cfg.MountPoint, cfg.LibraryDataRoot); err != nil {
				gameErr = err
			} else if repairGames || fallbackPending {
				gameErr = repairGamesOnceWithSync(cfg.LibraryFATRoot, cfg.LibraryDataRoot, marker, syncDir)
			} else {
				gameErr = migrateGamesOnceWithSync(cfg.LibraryFATRoot, cfg.LibraryDataRoot, marker, syncDir)
			}
			if gameErr != nil {
				bindErr = errors.Join(bindErr, gameErr)
			} else {
				// A completed migration marker can coexist with a recovery marker
				// while a previously missing p3 tree is being restored.
				fallbackPending, err = gamesFallbackPending(cfg.LibraryFATRoot)
				if err != nil {
					bindErr = errors.Join(bindErr, err)
				} else if fallbackPending {
					if err := markGamesFallbackWithSync(cfg.LibraryFATRoot, syncDir); err != nil {
						bindErr = errors.Join(bindErr, err)
						bindGames = false
					}
				}
				if !bindGames {
					return result, bindErr
				}
				if err := validateGameDestination(cfg.MountPoint, cfg.LibraryDataRoot); err != nil {
					bindErr = errors.Join(bindErr, err, markGamesFallbackWithSync(cfg.LibraryFATRoot, syncDir))
				} else if err := ensureBindTarget(cfg.LibraryFATRoot); err != nil {
					bindErr = errors.Join(bindErr, err, markGamesFallbackWithSync(cfg.LibraryFATRoot, syncDir))
				} else if err := cfg.Mounter.Bind(cfg.LibraryDataRoot, cfg.LibraryFATRoot); err != nil {
					bindErr = errors.Join(bindErr, err, markGamesFallbackWithSync(cfg.LibraryFATRoot, syncDir))
				} else {
					result.Bound = append(result.Bound, "games")
					// Keep the marker until the repaired p3 tree is actually
					// visible at the FAT path. A failed bind must remain retryable.
					if fallbackPending {
						if err := clearGamesFallbackWithSync(cfg.LibraryFATRoot, syncDir); err != nil {
							bindErr = errors.Join(bindErr, err)
						}
					}
				}
			}
		}
	}
	return result, bindErr
}
