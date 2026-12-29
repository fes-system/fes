// SPDX-License-Identifier: GPL-3.0-or-later

package mpu401

import (
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	cg "github.com/fes-system/fes/platform/embedded/fesos/computer/generated"
	"github.com/fes-system/fes/platform/embedded/fesos/hpswindow"
)

const serviceTickInterval = time.Millisecond

var nextGeneration atomic.Uint32

func allocGeneration() uint16 {
	for {
		v := uint16(nextGeneration.Add(1))
		if v != 0 {
			return v
		}
	}
}

// Service runs WindowService over the mapped [0x02500000, 0x02580000) HPS DDR
// region on a background goroutine with a ~1 ms tick.
type Service struct {
	region regionMem
	window WindowService
	sink   Sink

	mu      sync.Mutex
	running bool
	stats   Stats
	stopCh  chan struct{}
	done    chan struct{}
}

// OpenFromWindow maps the PC386 MPU-401 region from win and starts Service.
// A nil sink defaults to NullSink (MIDI TX drained, pcm_enable=0).
func OpenFromWindow(win *hpswindow.Window, sink Sink) (*Service, error) {
	if win == nil {
		return nil, hpswindow.ErrPoisoned
	}
	slice, err := win.GrantSlice(uint64(cg.FesPc386Mpu401WindowOffset), uint64(cg.FesPc386Mpu401WindowBytes))
	if err != nil {
		return nil, err
	}
	return Open(slice, win.Barrier, sink)
}

// Open initializes the MPU-401 control page on region and starts the worker goroutine.
// A nil sink defaults to NullSink (MIDI TX drained, pcm_enable=0).
func Open(region []byte, barrier func(), sink Sink) (*Service, error) {
	reg, err := newRegionMem(region, barrier)
	if err != nil {
		return nil, err
	}
	if sink == nil {
		sink = NullSink{}
	}
	sink.Reset()

	s := &Service{
		region:  reg,
		sink:    sink,
		running: true,
		stopCh:  make(chan struct{}),
		done:    make(chan struct{}),
	}
	gen := allocGeneration()
	if err := s.window.Init(reg, gen, sink.HasAudio()); err != nil {
		return nil, err
	}
	go s.workerMain()
	return s, nil
}

func (s *Service) workerMain() {
	defer close(s.done)
	ticker := time.NewTicker(serviceTickInterval)
	defer ticker.Stop()

	for {
		select {
		case <-s.stopCh:
			return
		default:
		}
		s.window.Step(s.region, s.sink, DefaultMaxPcmFrames, DefaultTargetPcmFrames)
		st := s.window.Stats(s.region)
		s.mu.Lock()
		s.stats = st
		s.mu.Unlock()
		runtime.Gosched()

		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
		}
	}
}

// Stop halts the worker goroutine and zeroes HostCtl only after the worker exits.
// Stop is safe to call multiple times or on a nil receiver.
func (s *Service) Stop() {
	if s == nil {
		return
	}
	s.mu.Lock()
	if !s.running {
		s.mu.Unlock()
		return
	}
	s.running = false
	stopCh := s.stopCh
	done := s.done
	s.mu.Unlock()

	close(stopCh)
	if done != nil {
		<-done
	}
	s.window.Shutdown(s.region)
	s.mu.Lock()
	s.sink = nil
	s.mu.Unlock()
}

// Running reports whether the background worker is active.
func (s *Service) Running() bool {
	if s == nil {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.running
}

// Stats returns the latest transport counters and core status flags.
func (s *Service) Stats() Stats {
	if s == nil {
		return Stats{}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stats
}
