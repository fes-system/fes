package catalogmanager

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"

	"github.com/fes-system/fes/sources/software/corecatalog"
	"github.com/fes-system/fes/sources/software/internal/bundledfirmware"
)

// FirmwareKit keeps the firmware and disks a kit takes from the catalog
// (ADR 0014): the kit host, which imports each object as the default for
// its core.
type FirmwareKit interface {
	// CatalogFirmware maps each catalog object the kit holds to its version.
	CatalogFirmware(context.Context) (map[string]string, error)
	// FirmwareCores is the cores the kit holds a system file for, from
	// its kit software or the catalog.
	FirmwareCores(context.Context) (map[string]bool, error)
	InstallCatalogFirmware(context.Context, string, []byte) error
}

// coreFirmware is idx's firmware entries for coreID.
func coreFirmware(idx corecatalog.IndexV2, coreID string) []corecatalog.FirmwareV2 {
	var out []corecatalog.FirmwareV2
	for _, fw := range idx.Firmware {
		if fw.CoreID == coreID {
			out = append(out, fw)
		}
	}
	return out
}

// installFirmware installs each of src's firmware entries for coreID that
// the kit does not hold at that version. have is what the kit holds, read
// once by the caller; installed entries are added to it.
func (m *Manager) installFirmware(ctx context.Context, src corecatalog.Source, idx corecatalog.IndexV2, coreID string, have map[string]string) error {
	var errs []error
	for _, fw := range coreFirmware(idx, coreID) {
		if v, ok := have[fw.ID]; ok && v == fw.Version {
			continue
		}
		archive, err := m.remote.FetchFirmwareArchive(ctx, src, fw)
		if err == nil {
			err = checkFirmwareArchive(archive, fw)
		}
		if err == nil {
			err = m.firmware.InstallCatalogFirmware(ctx, fw.ID, archive)
		}
		if err != nil {
			errs = append(errs, fmt.Errorf("firmware %s: %w", fw.ID, err))
			continue
		}
		have[fw.ID] = fw.Version
	}
	return errors.Join(errs...)
}

// heldFirmware reads what the kit holds, or nil when the manager keeps no
// firmware or idx lists none for coreIDs.
func (m *Manager) heldFirmware(ctx context.Context, idx corecatalog.IndexV2, coreIDs ...string) (map[string]string, bool, error) {
	if m.firmware == nil {
		return nil, false, nil
	}
	listed := false
	for _, id := range coreIDs {
		if len(coreFirmware(idx, id)) > 0 {
			listed = true
			break
		}
	}
	if !listed {
		return nil, false, nil
	}
	have, err := m.firmware.CatalogFirmware(ctx)
	if err != nil {
		return nil, false, err
	}
	return have, true, nil
}

// recordedCoreFirmware installs the catalog firmware of a core recorded
// from st that the kit is missing, so kits that installed a core before
// its firmware was listed catch up. held caches what the kit holds.
func (m *Manager) recordedCoreFirmware(ctx context.Context, st SourceState, coreID string, held map[string]map[string]string) error {
	if m.firmware == nil || st.Index == nil || len(coreFirmware(*st.Index, coreID)) == 0 {
		return nil
	}
	have, ok := held[st.Source.ID]
	if !ok {
		var err error
		have, err = m.firmware.CatalogFirmware(ctx)
		if err != nil {
			return fmt.Errorf("firmware for %s: %w", coreID, err)
		}
		held[st.Source.ID] = have
	}
	return m.installFirmware(ctx, st.Source, *st.Index, coreID, have)
}

// checkFirmwareArchive unpacks the archive and checks its manifest against
// the signed entry (ADR 0014), so an object listed for one core or ROM
// never replaces another's default. The kit host checks the archive again
// on its own.
func checkFirmwareArchive(archive []byte, fw corecatalog.FirmwareV2) error {
	dir, err := os.MkdirTemp("", "catalog-firmware-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	unpacked, err := bundledfirmware.Extract(archive, filepath.Join(dir, fw.ID))
	if err != nil {
		return err
	}
	return unpacked.MatchesEntry(fw)
}
