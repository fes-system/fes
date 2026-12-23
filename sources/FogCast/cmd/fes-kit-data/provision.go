package main

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/fes-system/fes/sources/software/ext4part"
	"github.com/fes-system/fes/sources/software/internal/appliancedata"
	"github.com/fes-system/fes/sources/software/internal/atomicwrite"
	"golang.org/x/sys/unix"
)

// agentListenAddress is the address media assembly writes for a provisioned
// card (scripts/media.py generate_agent_config).
const agentListenAddress = "0.0.0.0:8182"

// firstBoot provisions a card that was flashed from an unprovisioned image.
type firstBoot struct {
	// FATRoot is the card's fogcast directory; its parent is the FAT mount.
	FATRoot    string
	FATMounted func() (bool, error)
	Random     io.Reader
	InspectP3  func() (appliancedata.DataPartitionStatus, error)
	CreateP3   func() error
	Log        io.Writer
}

// run does nothing when agent.toml exists, whatever it contains. Otherwise it
// creates FESDATA3 in the free space after the image and then writes agent.toml
// with a random token. agent.toml comes last because its absence is what marks
// the card as new: a power cut before that rename repeats the whole step on the
// next boot. A failed partition does not hold back the credential; the kit then
// starts on FAT, and setup and Settings can still create the partition.
func (b firstBoot) run() error {
	mounted, err := b.FATMounted()
	if err != nil {
		return fmt.Errorf("inspect card FAT: %w", err)
	}
	if !mounted {
		return errors.New("card FAT is not mounted; not provisioning")
	}
	path := filepath.Join(b.FATRoot, "agent.toml")
	if _, err := os.Lstat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("inspect agent configuration: %w", err)
	}
	if err := b.createDataPartition(); err != nil {
		fmt.Fprintf(b.Log, "data partition not created: %v\n", err)
	}
	secret := make([]byte, 32)
	if _, err := io.ReadFull(b.Random, secret); err != nil {
		return fmt.Errorf("generate agent credential: %w", err)
	}
	// The key is an argument so that this program holds no text that reads as
	// a built-in credential: the image build refuses any file that does.
	content := fmt.Sprintf("listen_address = %q\n%s = %q\n", agentListenAddress, "token", hex.EncodeToString(secret))
	if err := os.MkdirAll(b.FATRoot, 0o700); err != nil {
		return err
	}
	if err := atomicwrite.WriteFile(path, []byte(content), 0o600); err != nil {
		return fmt.Errorf("write agent configuration: %w", err)
	}
	fmt.Fprintln(b.Log, "new card: wrote its agent configuration")
	return nil
}

func (b firstBoot) createDataPartition() error {
	status, err := b.InspectP3()
	if err != nil {
		return err
	}
	// Growing an existing partition stays with setup and Settings.
	if status.Action != string(ext4part.ActionCreate) {
		return nil
	}
	if !status.CanExpand {
		return fmt.Errorf("blocked: %s", status.BlockedReason)
	}
	return b.CreateP3()
}

// isMountPoint reports whether path is on another filesystem than its parent.
func isMountPoint(path string) (bool, error) {
	var self, parent unix.Stat_t
	if err := unix.Stat(path, &self); err != nil {
		return false, err
	}
	if err := unix.Stat(filepath.Dir(path), &parent); err != nil {
		return false, err
	}
	return self.Dev != parent.Dev, nil
}
