//go:build linux

// fes-boot is the fixed appliance bootstrap PID 1 and its watchdog child.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"

	"github.com/fes-system/fes/platform/internal/applianceboot"
	"github.com/fes-system/fes/platform/internal/bootlinux"
	release "github.com/fes-system/fes/sources/software/appliance"
	store "github.com/fes-system/fes/sources/software/appliance/store"
	"golang.org/x/sys/unix"
)

const factoryFile = "/etc/fes/factory.json"
const bootIDFile = "/proc/sys/kernel/random/boot_id"
const mountpoint = "/run/fes-root"

func main() {
	guard := flag.Bool("guard", false, "run independent trial watchdog")
	bootID := flag.String("boot-id", "", "trial boot identity")
	imageSHA := flag.String("image-sha256", "", "trial image identity")
	flag.Parse()
	var err error
	if *guard {
		err = guardMain(*bootID, *imageSHA)
	} else if os.Getpid() != 1 {
		err = errors.New("bootstrap must run as PID 1")
	} else {
		err = bootMain()
	}
	if err == nil && *guard {
		return
	}
	fmt.Fprintln(os.Stderr, "fes-boot:", err)
	if os.Getpid() == 1 {
		unix.Sync()
		_ = unix.Reboot(unix.LINUX_REBOOT_CMD_RESTART)
		// PID 1 must not exit if the syscall is unavailable. An armed trial guard
		// still resets the board. Console evidence remains for media failure.
		for {
			time.Sleep(time.Second)
		}
	}
	os.Exit(1)
}

func openStore(board string) (*store.Store, release.Manifest, error) {
	return openStoreAt(factoryFile, store.DefaultRoot, board)
}

func openStoreAt(factoryPath, releaseRoot, board string) (*store.Store, release.Manifest, error) {
	f, err := os.Open(factoryPath)
	if err != nil {
		return nil, release.Manifest{}, err
	}
	defer f.Close()
	factory, _, err := release.DecodeManifestForBoard(f, board)
	if err != nil {
		return nil, factory, err
	}
	s, err := store.NewForBoard(releaseRoot, factory, board)
	return s, factory, err
}

func bootMain() error {
	// DE10's kernel supplies the loop root and FAT mount. Terasic's DE25 boot
	// script supplies an ext4 partition root; this bootstrap mounts its FAT.
	for _, m := range []struct {
		source, target, kind string
		flags                uintptr
	}{
		{"proc", "/proc", "proc", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC},
		{"sysfs", "/sys", "sysfs", unix.MS_NOSUID | unix.MS_NODEV | unix.MS_NOEXEC},
		{"devtmpfs", "/dev", "devtmpfs", unix.MS_NOSUID},
		{"tmpfs", "/run", "tmpfs", unix.MS_NOSUID | unix.MS_NODEV},
	} {
		if err := unix.Mount(m.source, m.target, m.kind, m.flags, ""); err != nil && !errors.Is(err, unix.EBUSY) {
			return fmt.Errorf("mount %s: %w", m.target, err)
		}
	}
	board, err := bootlinux.ReadBootBoard("/etc/fes-board", runtime.GOARCH)
	if err != nil {
		return err
	}
	if board == release.BoardDE25 {
		if err := bootlinux.PrepareDe25BootVolume(); err != nil {
			return err
		}
	}
	if err := os.MkdirAll(mountpoint, 0755); err != nil {
		return err
	}
	raw, err := os.ReadFile(bootIDFile)
	if err != nil {
		return err
	}
	s, factory, err := openStore(board)
	if err != nil {
		return err
	}
	return applianceboot.Run(context.Background(), s, factory.ImageSHA256, strings.TrimSpace(string(raw)), linuxPlatform{board: board})
}

func guardMain(bootID, image string) error {
	ready := os.NewFile(3, "armed-ack")
	if ready == nil {
		return errors.New("missing guard acknowledgement pipe")
	}
	defer ready.Close()
	board, err := bootlinux.ReadBootBoard("/etc/fes-board", runtime.GOARCH)
	if err != nil {
		return err
	}
	if err := trialSupported(board); err != nil {
		return err
	}
	s, _, err := openStore(board)
	if err != nil {
		return err
	}
	cfg := bootlinux.GuardConfig{BootID: bootID, ImageSHA256: image}
	if board == release.BoardDE25 {
		cfg.Device = "/dev/watchdog0"
		cfg.ExpectedDevice, err = bootlinux.PrepareDe25WatchdogReset()
	} else {
		err = bootlinux.PrepareSoCFPGAWatchdogReset()
	}
	if err != nil {
		return err
	}
	return bootlinux.RunGuard(context.Background(), cfg, ready,
		func(ctx context.Context, id, hash string) (bool, error) {
			return s.ConfirmedContext(ctx, id, hash)
		})
}

type linuxPlatform struct{ board string }
type linuxRoot struct{ *bootlinux.Root }

func (linuxPlatform) Prepare(path string) (applianceboot.Root, error) {
	root, err := bootlinux.PrepareRoot(path, mountpoint)
	if err != nil {
		return nil, err
	}
	return linuxRoot{root}, nil
}
func (linuxRoot linuxRoot) Exec() error {
	return linuxRoot.PivotAndExec("/sbin/init", []string{"/sbin/init"}, []string{"PATH=/sbin:/bin:/usr/sbin:/usr/bin", "HOME=/", "TERM=linux"})
}
func trialSupported(board string) error {
	if board != release.Board && board != release.BoardDE25 {
		return errors.New("trial watchdog recovery requires a qualified DE10-nano or DE25-nano board")
	}
	return nil
}

func (p linuxPlatform) Arm(ctx context.Context, choice store.Selection) error {
	if err := trialSupported(p.board); err != nil {
		return err
	}
	_, err := bootlinux.StartGuard(ctx, "/sbin/init", []string{"--guard", "--boot-id", choice.BootID, "--image-sha256", choice.Manifest.ImageSHA256})
	return err
}
func (linuxPlatform) Ticket(choice store.Selection) error {
	return writeTicket(filepath.Join(store.DefaultRoot, "boot.json"), choice)
}
func writeTicket(path string, choice store.Selection) error {
	return store.WriteBootTicket(path, choice.BootID, choice.Manifest.ImageSHA256, choice.Trial, choice.FallbackImageSHA256)
}
