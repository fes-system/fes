// SPDX-License-Identifier: GPL-3.0-or-later
package scanout

import (
	"context"
	"errors"
	"image"
	"time"

	"github.com/fes-system/fes/platform/de25runtime/cpuhdmi"
)

// Menu draws the launcher directly into the inactive OS scanout slot.
type Menu struct {
	owner      *Owner
	grant      *Grant
	output     []byte
	generation uint64
}

func OpenMenu(ctx context.Context) (*Menu, error) {
	owner, err := OpenOwner(DefaultDevicePath)
	if err != nil {
		return nil, err
	}
	m := &Menu{owner: owner}
	ok := false
	defer func() {
		if !ok {
			_ = m.Close()
		}
	}()
	m.grant, err = owner.AllocGrant()
	if err != nil {
		return nil, err
	}
	info, err := m.grant.Info()
	if err != nil {
		return nil, err
	}
	if err = checkGeometry(info); err != nil {
		return nil, err
	}
	m.generation = info.Generation
	m.output, err = m.grant.Map(int(info.AllocationBytes))
	if err != nil {
		return nil, err
	}
	if err = m.Submit(ctx, make([]byte, cpuhdmi.OutWidth*cpuhdmi.OutHeight*4)); err != nil {
		return nil, err
	}
	ok = true
	return m, nil
}

func checkGeometry(info Info) error {
	if info.Slots != cpuhdmi.ScanoutSlotCount || info.SlotBytes != cpuhdmi.ScanoutSlotBytes || info.AllocationBytes != cpuhdmi.ScanoutSlotCount*cpuhdmi.ScanoutSlotBytes || info.Width != cpuhdmi.OutWidth || info.Height != cpuhdmi.OutHeight || info.Stride != cpuhdmi.OutWidth*4 {
		return errors.New("scanout: incompatible grant geometry")
	}
	return nil
}

func (m *Menu) Picture() image.Rectangle {
	return image.Rect(0, 0, cpuhdmi.OutWidth, cpuhdmi.OutHeight)
}
func (m *Menu) Submit(ctx context.Context, pixels []byte) error {
	if len(pixels) != cpuhdmi.OutWidth*cpuhdmi.OutHeight*4 {
		return errors.New("scanout: wrong launcher frame size")
	}
	ctx, cancel := context.WithTimeout(ctx, 150*time.Millisecond)
	defer cancel()
	var seq uint32
	for {
		info, err := m.grant.Poll(m.generation)
		if err != nil {
			return err
		}
		if seq != 0 && info.DisplayedSequence == seq {
			return nil
		}
		if seq == 0 && info.BackSlot < cpuhdmi.ScanoutSlotCount {
			off := int(info.BackSlot) * cpuhdmi.ScanoutSlotBytes
			copy(m.output[off:off+len(pixels)], pixels)
			seq = info.AcceptedSequence + 1
			if seq == 0 {
				seq = 1
			}
			if err = m.grant.Publish(m.generation, seq, info.BackSlot); err != nil {
				return err
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(500 * time.Microsecond):
		}
	}
}

// The owner retains a recovery reference even after the client FD is
// closed. Finish the kernel's STOP/drain proof before changing overlays,
// then wait for the last mapping and grant reference to disappear.
func (o *Owner) retireScanout(g *Grant) error {
	if g == nil {
		return nil
	}
	err := errors.Join(waitDrain(o.Reap), g.Close())
	if err != nil {
		return err
	}
	return waitDrain(o.Idle)
}

func waitDrain(poll func() (bool, error)) error {
	deadline := time.Now().Add(time.Second)

	for {
		done, err := poll()
		if err != nil || done {
			return err
		}
		if !time.Now().Before(deadline) {
			return context.DeadlineExceeded
		}
		time.Sleep(time.Millisecond)
	}
}
func (m *Menu) Close() error {
	return errors.Join(m.owner.retireScanout(m.grant), m.owner.Close())
}

// ScanoutState reads the currently latched hardware sequence.
func (m *Menu) ScanoutState() (Info, error) { return m.grant.Poll(m.generation) }

// While the previous frame waits for vblank, both slots belong to scanout.
// Do not treat this normal transition as a permanent worker failure.
func (g *Grant) waitBackSlot(generation uint64) (uint8, error) {
	deadline := time.Now().Add(150 * time.Millisecond)
	for {
		info, err := g.Poll(generation)
		if err != nil {
			return 0, err
		}
		if info.State&(StateUncertain|StateRevoked) != 0 {
			return 0, errors.New("scanout: grant lost")
		}
		if info.State&StatePending == 0 {
			if info.BackSlot >= cpuhdmi.ScanoutSlotCount {
				return 0, errors.New("scanout: no writable slot")
			}
			return uint8(info.BackSlot), nil
		}
		if !time.Now().Before(deadline) {
			return 0, context.DeadlineExceeded
		}
		time.Sleep(250 * time.Microsecond)
	}
}
