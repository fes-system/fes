// SPDX-License-Identifier: GPL-3.0-or-later

package i2c_test

import (
	"context"
	"sync"
	"testing"

	"github.com/fes-system/fes/platform/de25runtime/adv7513"
	"github.com/fes-system/fes/platform/embedded/fesos/i2c"
)

var _ adv7513.Bus = (*i2c.Controller)(nil)

type advProbeSlave struct {
	mu   sync.Mutex
	regs [256]byte
}

type dwAdvSim struct {
	mu           sync.Mutex
	tar          uint8
	enabled      bool
	rawIntr      uint32
	abrtSrc      uint32
	slaves       map[uint8]*advProbeSlave
	rxFIFO       []byte
	txHasReg     bool
	txReg        uint8
	txData       []byte
	pendingReads int
}

func (b *dwAdvSim) Read32(offset uint32) uint32 {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch offset {
	case i2c.RegCompType:
		return i2c.DWCompType
	case i2c.RegCompParam1:
		return (15 << 16) | (15 << 8)
	case i2c.RegEnableStatus:
		if b.enabled {
			return 1
		}
		return 0
	case i2c.RegRawIntrStat, i2c.RegIntrStat:
		return b.rawIntr
	case i2c.RegTxAbrtSource:
		return b.abrtSrc
	case i2c.RegStatus:
		st := uint32((1 << 1) | (1 << 2))
		if len(b.rxFIFO) > 0 {
			st |= 1 << 3
		}
		return st
	case i2c.RegDataCmd:
		v := b.rxFIFO[0]
		b.rxFIFO = b.rxFIFO[1:]
		return uint32(v)
	case i2c.RegClrIntr, i2c.RegClrTxAbrt:
		b.rawIntr, b.abrtSrc = 0, 0
		return 0
	case i2c.RegClrStopDet:
		b.rawIntr &^= 1 << 9
		return 0
	default:
		return 0
	}
}

func (b *dwAdvSim) Write32(offset uint32, val uint32) {
	b.mu.Lock()
	defer b.mu.Unlock()
	switch offset {
	case i2c.RegTar:
		b.tar = uint8(val & 0x7f)
	case i2c.RegEnable:
		b.enabled = val&1 != 0
	case i2c.RegDataCmd:
		sl := b.slaves[b.tar]
		if sl == nil {
			b.rawIntr |= 1 << 6
			b.abrtSrc = 1 << 0
			return
		}
		if val&(1<<8) != 0 {
			b.pendingReads++
			sl.mu.Lock()
			b.rxFIFO = append(b.rxFIFO, sl.regs[b.txReg])
			sl.mu.Unlock()
			b.txReg++
		} else if !b.txHasReg {
			b.txHasReg = true
			b.txReg = byte(val)
		} else {
			b.txData = append(b.txData, byte(val))
		}
		if val&(1<<9) != 0 {
			if b.txHasReg && b.pendingReads == 0 {
				sl.mu.Lock()
				for i, d := range b.txData {
					sl.regs[b.txReg+uint8(i)] = d
				}
				sl.mu.Unlock()
			}
			b.rawIntr |= 1 << 9
			b.txHasReg, b.txReg, b.txData, b.pendingReads = false, 0, nil, 0
		}
	}
}

func TestControllerDrivesADV7513(t *testing.T) {
	adv := &advProbeSlave{}
	adv.regs[adv7513.RegChipRevision] = adv7513.ExpectedChipRevision
	adv.regs[adv7513.RegStatus] = adv7513.StatusLinkReady
	adv.regs[adv7513.RegPllStatus] = adv7513.PllLocked
	adv.regs[adv7513.RegVicDetected] = adv7513.Vic720p60 << adv7513.VicShift

	bus, err := i2c.Open(&dwAdvSim{
		slaves: map[uint8]*advProbeSlave{adv7513.MainMapAddr7Bit: adv},
	}, i2c.Config{Speed: i2c.SpeedFast})
	if err != nil {
		t.Fatal(err)
	}
	dev, err := adv7513.New(bus, adv7513.Config{})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	rev, err := dev.ChipRevision(ctx)
	if err != nil || rev != adv7513.ExpectedChipRevision {
		t.Fatalf("ChipRevision = (%#x, %v), want %#x", rev, err, adv7513.ExpectedChipRevision)
	}
	if err := dev.InitMenu720p60(ctx); err != nil {
		t.Fatalf("InitMenu720p60: %v", err)
	}
	st, err := dev.Status(ctx)
	if err != nil || !st.HPD || !st.MonitorSense || !st.PoweredUp || !st.PLLLocked || st.DetectedVIC != adv7513.Vic720p60 {
		t.Fatalf("Status = %+v, err=%v", st, err)
	}
}
