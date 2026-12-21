// SPDX-License-Identifier: GPL-3.0-or-later

package nativefabric

import (
	"context"
	"fmt"
	"io"
	"time"

	"github.com/fes-system/fes/platform/embedded/fesos/atapaged"
	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/embedded/fesos/prshell"
	"github.com/fes-system/fes/sources/software/corepackage"
	"github.com/fes-system/fes/sources/software/protocol"
)

type prShellAtaWindow interface {
	PagedAtaWindow() (*hpswindow.Window, error)
}

// prShellAtaMedia retains the immutable staged image and the per-game delta
// until the held persona has been drained and the delta has been saved.
type prShellAtaMedia struct {
	disk   protocol.StagedDisk
	base   atapaged.BaseImage
	closer io.Closer
	store  atapaged.DeltaStore
	window *hpswindow.Window
	server *atapaged.Server
	owned  bool
}

func (p *programService) preparePRShellAta(ctx context.Context, req protocol.HdmiPrShellRequest) (*prShellAtaMedia, error) {
	if req.ATADisk == nil {
		return nil, nil
	}
	if req.Persona != "pc286" && req.Persona != "fes.pc286" {
		return nil, fmt.Errorf("hard disk is supported for the pc286 persona")
	}
	if p.store == nil {
		return nil, fmt.Errorf("hard-disk storage is unavailable")
	}
	probe, err := p.store.ProbeDiskImage(ctx, req.ATADisk.SHA256)
	if err != nil {
		return nil, err
	}
	if !probe.Staged || probe.Size != req.ATADisk.Size {
		return nil, fmt.Errorf("hard-disk image is not staged with the requested size")
	}
	base, closer, err := p.store.OpenBaseImage(ctx, packagestore.TapeRequest{
		Path: p.store.DiskImagePath(req.ATADisk.SHA256), Format: packagestore.AtaDiskFormat,
		SHA256: req.ATADisk.SHA256, Size: req.ATADisk.Size,
	})
	if err != nil {
		return nil, err
	}
	media := &prShellAtaMedia{disk: *req.ATADisk, base: base, closer: closer}
	key := packagestore.ATADeltaStoreKey("fes.pc286", req.GameID, req.ATADisk.SHA256)
	media.store, err = p.store.OpenATADeltaStore(ctx, key)
	if err == nil && media.store == nil {
		err = fmt.Errorf("persistent hard-disk store is unavailable")
	}
	if err == nil {
		var prior atapaged.CommittedState
		var exists bool
		prior, exists, err = media.store.LoadCommitted(ctx)
		if err == nil && exists && (prior.BaseSHA256 != media.disk.SHA256 || prior.Sectors != uint32(media.disk.Size/int64(atapaged.SectorBytes))) {
			err = fmt.Errorf("saved hard disk does not match the staged base image")
		}
	}
	if err != nil {
		_ = closer.Close()
		return nil, err
	}
	return media, nil
}

func (m *prShellAtaMedia) Prepare(ctx context.Context, desc corepackage.Descriptor, caps uint32, gp *prshell.BridgeGP, backend prshell.HPSWindowBackend) error {
	m.owned = true
	if desc.Core.ID != "fes.pc286" || caps&cg.FesComputerCapabilityMediaAtaDisk == 0 {
		return fmt.Errorf("persona does not provide the pc286 ATA disk")
	}
	provider, ok := backend.(prShellAtaWindow)
	if !ok {
		return fmt.Errorf("paged ATA window is unavailable")
	}
	var err error
	m.window, err = provider.PagedAtaWindow()
	if err != nil {
		return err
	}
	sectors := uint32(m.disk.Size / int64(atapaged.SectorBytes))
	m.server, err = atapaged.OpenFromWindow(m.window, m.base, sectors, m.store)
	if err != nil {
		return err
	}
	// The 286 BIOS can request LBA 0 immediately after release. Resolve its
	// saved or base sector while the persona is still held, before the timed
	// ATA request starts.
	if err = m.server.PrefetchSector(ctx, 0); err != nil {
		return fmt.Errorf("prepare pc286 boot sector: %w", err)
	}
	if err = m.server.Start(context.Background()); err != nil {
		return err
	}
	control, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	exchange := func(op, index uint32, arg uint16) (uint16, error) {
		return gp.Exchange(control, uint8(op), uint8(index), arg)
	}
	if _, err = exchange(cg.FesComputerOpcodeDiskControl, cg.FesComputerAtaDiskUnit, uint16(cg.FesComputerDiskControlPrepare)); err != nil {
		return err
	}
	g := m.disk.Geometry
	words := [...]uint16{uint16(sectors), uint16(sectors >> 16), g.Cylinders, g.Heads, g.SectorsPerTrack, 0, 0, uint16(g.Translation)}
	for i, word := range words {
		if _, err = exchange(cg.FesComputerOpcodeDiskCommit, uint32(i), word); err != nil {
			return err
		}
	}
	if _, err = exchange(cg.FesComputerOpcodeDiskControl, cg.FesComputerAtaDiskUnit, uint16(cg.FesComputerDiskControlCommit)); err != nil {
		return err
	}
	for {
		state, e := exchange(cg.FesComputerOpcodeDiskInfo, cg.FesComputerDiskInfoStateField, 0)
		if e != nil {
			return e
		}
		if uint32(state) == cg.FesComputerMediaStateReady {
			break
		}
		if uint32(state) != cg.FesComputerDiskStateVerifying {
			return fmt.Errorf("ATA disk commit ended in state %d", state)
		}
		select {
		case <-control.Done():
			return control.Err()
		case <-time.After(time.Millisecond):
		}
	}
	return m.store.SaveCommitted(control, atapaged.CommittedState{
		Sectors: sectors, Cylinders: g.Cylinders, Heads: g.Heads,
		SectorsPerTrack: g.SectorsPerTrack, Flags: uint16(g.Translation), BaseSHA256: m.disk.SHA256,
	})
}

// Save fences accepted disk writes while the guest and paged service can still
// complete them. Only mark the disk saved after its dirty chunks are durable.
func (m *prShellAtaMedia) Save(ctx context.Context, gp *prshell.BridgeGP) error {
	if gp == nil || m.window == nil || m.server == nil {
		return fmt.Errorf("paged ATA disk is unavailable during save")
	}
	if _, err := gp.Exchange(ctx, uint8(cg.FesComputerOpcodeDiskControl), uint8(cg.FesComputerAtaDiskUnit), uint16(cg.FesComputerDiskControlFreeze)); err != nil {
		return err
	}
	if err := m.window.Check(); err != nil {
		return err
	}
	if err := m.server.FlushDirty(ctx); err != nil {
		return err
	}
	if err := m.window.Check(); err != nil {
		return err
	}
	_, err := gp.Exchange(ctx, uint8(cg.FesComputerOpcodeDiskControl), uint8(cg.FesComputerAtaDiskUnit), uint16(cg.FesComputerDiskControlSaved))
	return err
}

func (m *prShellAtaMedia) Stop(ctx context.Context) error {
	if m.server != nil {
		if m.window == nil {
			return fmt.Errorf("paged ATA window is unavailable during save")
		}
		if err := m.window.WaitForQuiesce(ctx); err != nil {
			return err
		}
		if err := m.server.Stop(ctx); err != nil {
			return err
		}
		m.server = nil
	}
	if m.closer != nil {
		if err := m.closer.Close(); err != nil {
			return err
		}
		m.closer = nil
	}
	m.owned = false
	return nil
}
