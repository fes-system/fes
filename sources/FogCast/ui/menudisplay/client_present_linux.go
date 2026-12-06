//go:build linux

package menudisplay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"runtime/debug"
	"time"

	"golang.org/x/sys/unix"
)

// Close unmaps the granted window.
func (c *Client) Close() error {
	return c.ReleaseWindow()
}

// ReleaseWindow drops this client's grant mapping without ending the client.
// A later present may map the current generation again, including after a
// rejected launch. Callers must first drain their outstanding frame work.
func (c *Client) ReleaseWindow() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.closeWindowLocked()
}

func (c *Client) closeWindowLocked() error {
	if c.window == nil {
		return nil
	}
	if len(c.window.mapping) != 0 {
		if err := unix.Munmap(c.window.mapping); err != nil {
			return err
		}
	}
	c.window = nil
	return nil
}

// windowLocked maps generation's grant, once per generation. A blitter
// grant is mapped through its heap; any other grant covers the two slots.
func (c *Client) windowLocked(ctx context.Context, generation uint64) (*window, error) {
	current := c.window != nil && c.window.generation == generation
	frameMapping := false
	if current {
		if len(c.window.mapping) != 0 {
			return c.window, nil
		}
		frameMapping = c.window.frameMapping
	} else {
		if err := c.closeWindowLocked(); err != nil {
			return nil, err
		}
		// Only send the new opt-in when this generation advertises it. A
		// persistent server, including an older runtime, sees the same grant
		// request. An older client cannot claim a frame-mapped grant.
		status, err := c.Status(ctx)
		if err != nil {
			return nil, err
		}
		if !status.Available || status.Generation != generation {
			return nil, errors.New("menu generation unavailable")
		}
		frameMapping = status.FrameMapping
	}
	conn, err := c.dial(ctx)
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	request := map[string]any{"protocol": 2, "operation": "menu_frame_grant", "expected_generation": generation}
	if frameMapping {
		request["frame_mapping"] = true
	}
	if err := send(conn, request, -1); err != nil {
		return nil, err
	}
	granted, fds, err := receive(conn)
	if err != nil {
		return nil, err
	}
	if len(fds) != 1 {
		for _, fd := range fds {
			unix.Close(fd)
		}
		return nil, errors.New("menu grant did not return one descriptor")
	}
	defer unix.Close(fds[0])
	g := granted.MenuFrame
	if g == nil || g.Generation != generation || g.Format != Format || g.Slots != Slots || g.SlotBytes != SlotBytes ||
		g.FrameMapping != frameMapping || (g.FrameMapping && g.Blitter != nil) {
		return nil, errors.New("invalid menu grant")
	}
	size := Slots * SlotBytes
	if b := g.Blitter; b != nil {
		if b.ListOffset != ListOffset || b.Commands != ListCommands || b.CommandBytes != CommandBytes ||
			b.HeapOffset != HeapOffset || b.HeapBytes != HeapBytes {
			return nil, errors.New("unsupported menu blitter layout")
		}
		size = BlitWindowBytes
	}
	mapping, err := unix.Mmap(fds[0], 0, size, unix.PROT_READ|unix.PROT_WRITE, unix.MAP_SHARED)
	if err != nil {
		return nil, err
	}
	if current {
		c.window.mapping = mapping
		return c.window, nil
	}
	c.window = &window{generation: generation, mapping: mapping, frameMapping: frameMapping}
	if g.Blitter != nil {
		c.window.heap = newBlitHeap()
		c.window.minor = g.Blitter.Minor
	}
	return c.window, nil
}

// releaseFrameMapping preserves the slot/damage history for a remap of the
// same allocation. A failed unmap retains the mapping and refuses commit.
func (c *Client) releaseFrameMapping(w *window) error {
	if !w.frameMapping || len(w.mapping) == 0 {
		return nil
	}
	if err := unix.Munmap(w.mapping); err != nil {
		return err
	}
	w.mapping = nil
	return nil
}

// write draws rects of frame into slot.
func (w *window) write(slot int, frame []byte, rects []Rect) error {
	return w.guard(func() {
		dst := w.mapping[slot*SlotBytes : slot*SlotBytes+FrameBytes]
		for _, r := range rects {
			writeRect(dst, frame, r)
		}
	})
}

// guard runs a write into the mapping. The runtime revokes the grant if a
// lifecycle operation outlasts the preparation; the fault that follows is
// returned as an error instead of ending the process.
func (w *window) guard(write func()) (err error) {
	defer debug.SetPanicOnFault(debug.SetPanicOnFault(true))
	defer func() {
		if r := recover(); r != nil {
			if _, fault := r.(interface{ Addr() uintptr }); !fault {
				panic(r)
			}
			err = errors.New("menu window revoked while drawing")
		}
	}()
	write()
	return nil
}

// Grant maps generation's grant if it is not mapped yet and reports what it
// offers. Present and PresentBlit use the same mapping.
func (c *Client) Grant(ctx context.Context, generation uint64) (Grant, error) {
	if generation == 0 {
		return Grant{}, errors.New("invalid menu generation")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	w, err := c.windowLocked(ctx, generation)
	if err != nil {
		return Grant{}, err
	}
	if err := c.releaseFrameMapping(w); err != nil {
		return Grant{}, err
	}
	return Grant{Blitter: w.heap != nil, BlitterMinor: w.minor}, nil
}

func (c *Client) Present(ctx context.Context, generation uint64, pix []byte) (Result, error) {
	return c.present(ctx, generation, pix, nil)
}

// PresentDamage presents pix, a complete frame that differs from the frame
// the runtime is showing as damage.BaseSequence only inside damage.Rects.
// When the slot being drawn holds the frame before that one, only both
// frames' damage is written; otherwise the whole frame is.
func (c *Client) PresentDamage(ctx context.Context, generation uint64, pix []byte, damage Damage) (Result, error) {
	if !damage.valid() {
		return Result{}, errors.New("invalid menu damage")
	}
	return c.present(ctx, generation, pix, &damage)
}

func (c *Client) present(ctx context.Context, generation uint64, pix []byte, damage *Damage) (Result, error) {
	if generation == 0 || len(pix) != FrameBytes {
		return Result{}, errors.New("invalid menu frame")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var timing Timing
	began := time.Now()
	w, err := c.windowLocked(ctx, generation)
	if err != nil {
		return Result{}, err
	}
	conn, slot, err := c.begin(ctx, w, generation)
	if err != nil {
		return Result{}, err
	}
	releaseAttempted := false
	defer func() {
		if !releaseAttempted {
			_ = c.releaseFrameMapping(w)
		}
		// Closing abandons a preparation and can unblock lifecycle recovery.
		// End the peer mapping before signaling that abandonment too.
		conn.Close()
	}()
	staged := time.Now()
	timing.BeginUS = staged.Sub(began).Microseconds()
	rects := fullFrame
	if damage != nil && w.held[slot] != 0 && w.held[slot^1] == uint64(damage.BaseSequence) && w.held[slot]+1 == w.held[slot^1] {
		rects = slotUpdate(damage.Rects, w.damage)
	}
	// Until the commit completes, the slot holds no known frame.
	w.held[slot] = 0
	if err := w.write(slot, pix, rects); err != nil {
		w.held = [Slots]uint64{}
		return Result{}, err
	}
	committed := time.Now()
	timing.StageUS = committed.Sub(staged).Microseconds()
	timing.StagedPixels = int64(Damage{Rects: rects}.Pixels())
	commit := map[string]any{"protocol": 2, "operation": "menu_frame_commit", "generation": generation, "slot": slot}
	if len(rects) != 1 || rects[0] != fullFrame[0] {
		written := make([][4]int, len(rects))
		for i, r := range rects {
			written[i] = [4]int{r.X, r.Y, r.W, r.H}
		}
		commit["written"] = written
	}
	releaseAttempted = true
	if err := c.releaseFrameMapping(w); err != nil {
		return Result{}, err
	}
	result, err := finishFrame(conn, commit, generation, slot, committed, &timing)
	if err != nil {
		return result, err
	}
	w.held[slot] = result.DisplayedSequence
	w.damage = nil
	if damage != nil {
		w.damage = damage.Rects
	}
	return result, nil
}

// PresentBlit has the blitter draw frame into the slot scanout is not
// showing. It uploads the sources the heap does not hold, writes the list
// and commits it. A frame the blitter cannot hold returns ErrBlitTooLarge
// before any request. A blitter grant takes only lists after its first, so
// a client that uses it should send every later frame of the generation
// here.
func (c *Client) PresentBlit(ctx context.Context, generation uint64, frame BlitFrame) (Result, error) {
	if generation == 0 {
		return Result{}, errors.New("invalid menu frame")
	}
	if len(frame.Ops) == 0 {
		// An END would submit a slot holding the frame before last.
		return Result{}, errors.New("empty menu blit frame")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	var timing Timing
	began := time.Now()
	w, err := c.windowLocked(ctx, generation)
	if err != nil {
		return Result{}, err
	}
	if w.frameMapping {
		if err := c.releaseFrameMapping(w); err != nil {
			return Result{}, err
		}
		return Result{}, errors.New("frame-mapped menu grant has no blitter")
	}
	if w.heap == nil {
		return Result{}, errors.New("menu grant has no blitter")
	}
	if err := frame.check(w.minor); err != nil {
		return Result{}, err
	}
	placed, err := w.heap.place(frame)
	if err != nil {
		return Result{}, err
	}
	// Uploads are resident only once a commit has written them back.
	ok := false
	defer func() {
		if ok {
			w.heap.finish(placed)
		} else {
			w.heap.reset()
		}
	}()
	shared := w.prepared
	conn, slot, err := c.begin(ctx, w, generation)
	if err != nil {
		return Result{}, err
	}
	defer conn.Close()
	if w.prepared != shared+1 {
		// Another peer began a frame since this client's last and may have
		// written the heap. The frame fit, so it fits the empty heap.
		w.heap.reset()
		if placed, err = w.heap.place(frame); err != nil {
			return Result{}, err
		}
	}
	staged := time.Now()
	timing.BeginUS = staged.Sub(began).Microseconds()
	count := len(frame.Ops)
	var spans []Span
	if err := w.guard(func() {
		list := w.mapping[ListOffset : ListOffset+count*CommandBytes]
		spans = writeFrame(w.mapping[HeapOffset:BlitWindowBytes], list, frame, placed)
	}); err != nil {
		w.held = [Slots]uint64{}
		return Result{}, err
	}
	committed := time.Now()
	timing.StageUS = committed.Sub(staged).Microseconds()
	timing.Commands = int64(count)
	commit := map[string]any{"protocol": 2, "operation": "menu_frame_commit", "generation": generation, "slot": slot,
		"list": map[string]int{"first": 0, "count": count}}
	if len(spans) > 0 {
		uploaded := make([][2]int, len(spans))
		for i, s := range spans {
			uploaded[i] = [2]int{s.Offset, s.Bytes}
			timing.UploadBytes += int64(s.Bytes)
		}
		commit["uploaded"] = uploaded
	}
	// The slot holds a blitter frame, which CPU damage cannot build on.
	w.held = [Slots]uint64{}
	w.damage = nil
	result, err := finishFrame(conn, commit, generation, slot, committed, &timing)
	if err != nil {
		return result, err
	}
	ok = true
	return result, nil
}

// begin opens a frame: it asks the runtime for the slot to draw, and
// records the preparation in w.
func (c *Client) begin(ctx context.Context, w *window, generation uint64) (*net.UnixConn, int, error) {
	conn, err := c.dial(ctx)
	abort := func(failure error) (*net.UnixConn, int, error) {
		if release := c.releaseFrameMapping(w); release != nil {
			failure = fmt.Errorf("%w; frame unmap failed: %v", failure, release)
		}
		if conn != nil {
			conn.Close()
		}
		return nil, 0, failure
	}
	if err != nil {
		return abort(err)
	}
	if err := send(conn, map[string]any{"protocol": 2, "operation": "menu_frame_begin", "expected_generation": generation}, -1); err != nil {
		return abort(err)
	}
	prepared, fds, err := receive(conn)
	for _, fd := range fds {
		unix.Close(fd)
	}
	if err != nil {
		return abort(err)
	}
	p := prepared.MenuFrame
	if len(fds) != 0 || p == nil || p.Generation != generation || p.Slot == nil || *p.Slot < 0 || *p.Slot >= Slots || p.Preparation == 0 || p.DisplayedSequence != nil {
		return abort(errors.New("invalid menu preparation"))
	}
	w.prepared = p.Preparation
	return conn, *p.Slot, nil
}

// finishFrame sends a commit on the frame's connection and checks its completion.
func finishFrame(conn *net.UnixConn, commit map[string]any, generation uint64, slot int, committed time.Time, timing *Timing) (result Result, err error) {
	// Keep measured staging/commit work in failed-present traces too. A
	// refusal has no displayed identity or runtime timings to acknowledge.
	defer func() {
		timing.CommitUS = time.Since(committed).Microseconds()
		result.Timing = *timing
	}()
	if err := send(conn, commit, -1); err != nil {
		return Result{}, err
	}
	completed, extra, err := receive(conn)
	for _, other := range extra {
		unix.Close(other)
	}
	if err != nil {
		return Result{}, err
	}
	f := completed.MenuFrame
	if len(extra) != 0 || f == nil || f.Generation != generation || f.Slot == nil || *f.Slot != slot || f.DisplayedSequence == nil || f.Underflows > TransientUnderflowCap {
		return Result{}, errors.New("invalid menu frame completion")
	}
	if t := f.Timing; t != nil {
		timing.RuntimeCleanUS, timing.RuntimeBlitUS, timing.RuntimeSubmitUS, timing.RuntimeScanoutWaitUS = t.CleanUS, t.BlitUS, t.SubmitUS, t.ScanoutWaitUS
	}
	return Result{Generation: generation, DisplayedSequence: *f.DisplayedSequence, Underflows: f.Underflows, Timing: *timing}, nil
}
