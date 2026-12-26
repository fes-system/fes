// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
	"unsafe"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/sources/software/protocol"
)

const saveMemoryTimeout = 2 * time.Second

// saveMemory is a core's fes.fabric.de25-save-memory 1.0: battery RAM or an
// EEPROM whose image passes through the HPS window.
type saveMemory struct {
	window *hpswindow.Window
	size   uint32
	// The record; without a game nothing is kept.
	id       protocol.MediaRecordIdentity
	revision string
	image    []byte
}

// control returns a record's value, or 0 before its writer has put it there.
func (m *saveMemory) control(offset uint32) (uint32, error) {
	beat, err := m.window.GrantSlice(uint64(cg.FesDe25SaveMemoryWindowOffset+offset), 16)
	if err != nil {
		return 0, err
	}
	first := atomic.LoadUint64((*uint64)(unsafe.Pointer(&beat[0])))
	if uint32(first) != cg.FesDe25SaveMemoryMagic {
		return 0, nil
	}
	return uint32(first >> 32), nil
}

func (m *saveMemory) await(ctx context.Context, offset uint32) (uint32, error) {
	ctx, cancel := context.WithTimeout(ctx, saveMemoryTimeout)
	defer cancel()
	for {
		value, err := m.control(offset)
		if err != nil || value != 0 {
			return value, err
		}
		select {
		case <-ctx.Done():
			return 0, fmt.Errorf("save memory: the core did not answer: %w", ctx.Err())
		case <-time.After(100 * time.Microsecond):
		}
	}
}

// restoreSaveMemory hands the held core the game's image, or tells it to keep
// its own blank contents. An empty game ID keeps no record.
func restoreSaveMemory(ctx context.Context, window *hpswindow.Window, store *packagestore.Store, id protocol.MediaRecordIdentity) (*saveMemory, error) {
	m := &saveMemory{window: window, id: id, revision: protocol.MediaRecordAbsent}
	var err error
	if m.size, err = m.await(ctx, cg.FesDe25SaveMemoryOfferOffset); err != nil {
		return nil, err
	}
	if m.size > cg.FesDe25SaveMemoryMaxBytes {
		return nil, errors.New("save memory: the core offers an invalid size")
	}
	source := cg.FesDe25SaveMemoryRestoreBlank
	if id.GameID != "" {
		image, revision, present, err := store.LoadMediaRecord(ctx, id, packagestore.LayoutSaveMemory)
		if err != nil {
			return nil, err
		}
		m.revision = revision
		if present {
			if uint32(len(image)) != m.size {
				return nil, fmt.Errorf("%w: saved memory length %d != %d", packagestore.ErrIncompatibleData, len(image), m.size)
			}
			area, err := window.GrantSlice(uint64(cg.FesDe25SaveMemoryWindowOffset+cg.FesDe25SaveMemoryRestoreImageOffset), uint64(m.size))
			if err != nil {
				return nil, err
			}
			copy(area, image)
			m.image = image
			source = cg.FesDe25SaveMemoryRestoreImage
		}
	}
	beat, err := window.GrantSlice(uint64(cg.FesDe25SaveMemoryWindowOffset+cg.FesDe25SaveMemoryRestoreOffset), 16)
	if err != nil {
		return nil, err
	}
	clear(beat[8:])
	window.Barrier()
	atomic.StoreUint64((*uint64)(unsafe.Pointer(&beat[0])), uint64(source)<<32|uint64(cg.FesDe25SaveMemoryMagic))
	window.Barrier()
	ready, err := m.await(ctx, cg.FesDe25SaveMemoryReadyOffset)
	if err != nil {
		return nil, err
	}
	if ready != source {
		return nil, errors.New("save memory: the core did not take the saved image")
	}
	return m, nil
}

// capture returns the image to store, or nil when nothing new was saved. The
// machine is held and the window drained, so the core has copied its last write.
func (m *saveMemory) capture() ([]byte, error) {
	if m.id.GameID == "" {
		return nil, nil
	}
	sequence, err := m.control(cg.FesDe25SaveMemoryHeadOffset)
	if err != nil || sequence == 0 {
		return nil, err
	}
	offset := cg.FesDe25SaveMemoryEvenImageOffset
	if sequence&1 != 0 {
		offset = cg.FesDe25SaveMemoryOddImageOffset
	}
	area, err := m.window.GrantSlice(uint64(cg.FesDe25SaveMemoryWindowOffset+offset), uint64(m.size))
	if err != nil {
		return nil, err
	}
	m.window.Barrier()
	image := append([]byte(nil), area...)
	if string(image) == string(m.image) {
		return nil, nil
	}
	return image, nil
}
