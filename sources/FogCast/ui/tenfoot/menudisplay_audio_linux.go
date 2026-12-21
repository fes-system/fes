//go:build linux

package tenfoot

import (
	"context"
	"sync"
	"time"
)

// menuDisplayAudioPlayer dispatches short 48 kHz stereo PCM UI blips to the
// local runtime without ever blocking the Tenfoot event loop. Pending bursts
// use latest-wins replacement so rapid navigation never accumulates latency.
type menuDisplayAudioPlayer struct {
	sink   func(context.Context, []int16) error
	ctx    context.Context
	cancel context.CancelFunc
	ch     chan []int16
	done   chan struct{}

	mu     sync.Mutex
	closed bool
	wg     sync.WaitGroup
}

func newMenuDisplayAudioPlayer(parent context.Context, sink func(context.Context, []int16) error) *menuDisplayAudioPlayer {
	if parent == nil {
		parent = context.Background()
	}
	ctx, cancel := context.WithCancel(parent)
	p := &menuDisplayAudioPlayer{
		sink:   sink,
		ctx:    ctx,
		cancel: cancel,
		ch:     make(chan []int16, 1),
		done:   make(chan struct{}),
	}
	p.wg.Add(1)
	go p.run()
	return p
}

func (p *menuDisplayAudioPlayer) PlayMenuSound(_ MenuSoundKind, pcm48kStereo []int16) {
	if p == nil || p.sink == nil || len(pcm48kStereo) < 2 {
		return
	}
	cp := append([]int16(nil), pcm48kStereo...)
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	select {
	case <-p.ch:
	default:
	}
	select {
	case p.ch <- cp:
	default:
	}
	p.mu.Unlock()
}

func (p *menuDisplayAudioPlayer) run() {
	defer p.wg.Done()
	for {
		select {
		case <-p.done:
			return
		case <-p.ctx.Done():
			return
		case pcm := <-p.ch:
			reqCtx, cancel := context.WithTimeout(p.ctx, 150*time.Millisecond)
			_ = p.sink(reqCtx, pcm)
			cancel()
		}
	}
}

func (p *menuDisplayAudioPlayer) Close() {
	if p == nil {
		return
	}
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return
	}
	p.closed = true
	close(p.done)
	p.cancel()
	p.mu.Unlock()
	p.wg.Wait()
}
