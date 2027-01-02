//go:build linux

package tenfoot

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"sync"
	"syscall"
	"time"

	"github.com/fes-system/fes/sources/software/hostclient"
	"github.com/fes-system/fes/sources/software/ui/gfx"
	"github.com/fes-system/fes/sources/software/ui/menudisplay"
)

// The kernel input_event timeval has two native longs. Do not use the
// 16-byte ARM proof-command format on 64-bit development hosts.
const nativeEventSize = 2*(strconv.IntSize/8) + 8

func decodeNativeEvent(b []byte) (uint16, uint16, int32) {
	tail := b[len(b)-8:]
	return binary.NativeEndian.Uint16(tail), binary.NativeEndian.Uint16(tail[2:]), int32(binary.NativeEndian.Uint32(tail[4:]))
}

func appendNativeEvent(b []byte, typ, code uint16, value int32) []byte {
	b = append(b, make([]byte, nativeEventSize)...)
	tail := b[len(b)-8:]
	binary.NativeEndian.PutUint16(tail, typ)
	binary.NativeEndian.PutUint16(tail[2:], code)
	binary.NativeEndian.PutUint32(tail[4:], uint32(value))
	return b
}

func runFramebuffer(ctx context.Context, opts Options) error {
	dev, err := gfx.OpenLinuxFB(opts.Framebuffer)
	if err != nil {
		return err
	}
	defer dev.Close()
	original := append([]byte(nil), dev.Destination()...)
	defer copy(dev.Destination(), original)
	return runDirectDisplay(ctx, opts, dev, "linuxfb")
}

// runDirectDisplay is the app, evdev, smoke, and present loop shared by
// linuxfb and menu-display. linuxfb still restores the mapped bytes itself.
func runDirectDisplay(ctx context.Context, opts Options, dev directDisplay, label string) (resultErr error) {
	opts = sizedOptions(opts, dev)
	app, err := configuredApp(opts)
	if err != nil {
		return err
	}
	if bt := startLinuxBluetooth(ctx, opts); bt != nil {
		if err := app.SetBluetooth(bt); err != nil {
			bt.Close()
			return err
		}
		defer bt.Close()
	}
	if display, ok := dev.(*gfx.MenuDisplay); ok {
		app.SetMenuDisplay(display)
		if !opts.Smoke {
			stopDisplayIPC, err := app.startKitDisplayIPC(ctx)
			if err != nil {
				return fmt.Errorf("launcher display control: %w", err)
			}
			defer stopDisplayIPC()
			err = app.reconcileDisplayStartupRetry(ctx, menudisplay.New(opts.MenuSocket))
			if err != nil {
				return fmt.Errorf("launcher display startup: %w", err)
			}
			audioClient := menudisplay.New(opts.MenuSocket)
			audioPlayer := newMenuDisplayAudioPlayer(ctx, audioClient.PlayMenuAudio)
			app.SetMenuAudio(audioPlayer)
			app.SetDisplayRefreshSetter(func(ctx context.Context, hz int) error {
				err := audioClient.SetDisplayRefresh(ctx, hz)
				if errors.Is(err, menudisplay.ErrUnsupported) {
					return ErrDisplayRefreshUnsupported
				}
				return err
			})
			app.SetDisplayEDIDReader(audioClient.DisplayEDID)
			defer func() {
				app.SetMenuAudio(nil)
				app.SetDisplayRefreshSetter(nil)
				app.SetDisplayEDIDReader(nil)
				audioPlayer.Close()
			}()
		}
		app.logKitMenuReadiness()
	}
	inputSpec := opts.Input
	if opts.Smoke {
		inputSpec = "none"
	}
	inputs, err := openNativeInputs(inputSpec, label, app.padProfile)
	if err != nil {
		app.Stop()
		return err
	}
	service, err := configureNativeKeyboardService(app, inputs, nativeKeyboardInputEnabled(opts))
	if err != nil {
		inputs.close()
		app.Stop()
		return err
	}
	inputs.usePlayerChoices(app.padPlayer)
	if err := app.SetPlayerPortController(&inputs.ports); err != nil {
		inputs.close()
		app.Stop()
		return err
	}
	inputs.seed(app)
	if opts.Smoke {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, opts.SmokeTimeout)
		defer cancel()
	}
	app.Start(ctx)
	if service != nil {
		service.start()
	}
	defer func() {
		// The display context is commonly already canceled here. A future
		// v2 worker must own a distinct lifetime that survives until Stop.
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		if service != nil {
			app.nativeKeyboardBeginShutdown()
		}
		var workerErr error
		stop := func() {
			if service != nil {
				workerCtx, workerCancel := context.WithTimeout(context.Background(), 2*time.Second)
				workerErr = service.stop(workerCtx)
				workerCancel()
			}
			app.Stop()
		}
		err := shutdownNativeInputSequence(shutdownCtx, inputs.localKeyboardGate != nil, inputs.retireNativeKeyboards, app.nativeKeyboardAwaitRetirement, stop, inputs.close)
		err = errors.Join(err, workerErr)
		if err != nil {
			resultErr = errors.Join(resultErr, err)
		}
	}()
	return framebufferLoop(ctx, opts, app, dev, inputs.poll, label)
}

type directDisplay interface {
	gfx.Device
	Config() gfx.FBConfig
}

// playInputInterval is how often a running machine's mouse and pads are read.
const playInputInterval = 4 * time.Millisecond

// framebufferLoop renders the shared App; it never programs an FPGA or
// launches a title during smoke checks. Injected input/device keep it testable.
func framebufferLoop(ctx context.Context, opts Options, app *App, dev gfx.Device, poll func(*App, time.Time) (bool, error), label string) error {
	painter := gfx.NewFrameCache(dev)
	textures, labels := map[string]gpuTexture{}, map[string]gpuTexture{}
	defer destroyTextures(dev, textures)
	ticker := time.NewTicker(time.Second / 30)
	defer ticker.Stop()
	// A machine reads its mouse and pads every video frame, so while one has
	// them they are read far more often than the menu is drawn.
	playInput := time.NewTicker(playInputInterval)
	defer playInput.Stop()
	var playInputDue <-chan time.Time
	parked := false
	frames := 0
	defer app.reportSessionReady(false, 0)
	var hold presentHold
	var presentLog *menuPresentLog
	if display, ok := dev.(*gfx.MenuDisplay); ok {
		presentLog = newMenuPresentLog(label, os.Stderr)
		// stderr is the supervisor log. /dev/console is the serial console
		// when the supervisor itself was detached onto /dev/null.
		if console, err := os.OpenFile("/dev/console", os.O_WRONLY|syscall.O_NOCTTY, 0); err == nil {
			presentLog.console = console
			defer console.Close()
		}
		display.SetPresentAckSink(presentLog.ack)
		defer display.SetPresentAckSink(nil)
	}
	defer app.abortStartupFrame()
	startupDeadline := time.Now().Add(5 * time.Second)
	trace, stopTrace := startFrameTrace(ctx, app, dev, painter, label)
	defer stopTrace()
	for {
		select {
		case <-ctx.Done():
			if opts.Smoke {
				return fmt.Errorf("%s smoke: %w", label, ctx.Err())
			}
			return nil
		case due := <-playInputDue:
			quit, err := poll(app, due)
			if err != nil {
				return err
			}
			if quit {
				return nil
			}
			if !app.coreOwnsPadInput() {
				playInputDue = nil
			}
		case scheduled := <-ticker.C:
			app.mu.Lock()
			ipcFailure := app.displayIPCFailure
			app.mu.Unlock()
			select {
			case err := <-ipcFailure:
				return fmt.Errorf("launcher display control stopped: %w", err)
			default:
			}
			// The ticker delivers its scheduled time, which is already in
			// the past when this iteration starts late. Trace from the
			// moment work begins; App timing still uses the schedule.
			started := time.Now()
			fenced, startupErr := app.checkStartupFrame(dev, time.Now().After(startupDeadline))
			if startupErr != nil {
				return startupErr
			}
			var quit bool
			var err error
			if !fenced {
				quit, err = poll(app, scheduled)
			}
			if err != nil {
				return err
			}
			if quit {
				return nil
			}
			playInputDue = nil
			if !fenced && app.coreOwnsPadInput() {
				playInputDue = playInput.C
			}
			polled := time.Now()
			app.Tick(scheduled)
			ticked := time.Now()
			snap := app.Snapshot()
			if display, ok := dev.(*gfx.MenuDisplay); ok && (snap.Surround.Active || snap.Surround.Machine != "") {
				snap.Surround.Picture = display.SessionPicture()
				snap.Surround.Paused = display.SessionPaused()
			}
			snapped := time.Now()
			wasPaused := hold.paused
			skip, pauseErr := hold.skip(ctx, dev, snap)
			if pauseErr != nil {
				app.completeHostLaunchHandoff(pauseErr)
				if display, ok := dev.(*gfx.MenuDisplay); ok {
					display.Resume()
				}
				hold.armed = false
				hold.paused = false
			} else if hold.paused {
				app.completeHostLaunchHandoff(nil)
			}
			if presentLog != nil && hold.paused != wasPaused {
				presentLog.hold(hold.paused)
			}
			_, menuDevice := dev.(*gfx.MenuDisplay)
			app.reportSessionReady(menuDevice && skip && pauseErr == nil && hold.paused, snap.sessionObservation)
			if !skip {
				before := menuQueuedSeq(dev)
				if display, ok := dev.(*gfx.MenuDisplay); ok && snap.displayFrameRequest != 0 {
					display.ForceNextFrame()
				}
				parked = presentFrame(painter, snap, textures, labels, parked)
				after := menuQueuedSeq(dev)
				if snap.displayFrameRequest != 0 && after > before {
					app.submittedDisplayFrame(snap.displayFrameRequest, after)
				}
				trace.tick(started, polled, ticked, snapped, time.Now(), before, after, snap)
			}
			frames++
			if opts.Smoke {
				if snap.Room.Open && !snap.Room.Starting && snap.Room.Err != "" {
					return fmt.Errorf("%s smoke: %s: %s", label, snap.Room.ID, snap.Room.Err)
				}
				// Home is up and has read the host's library; first-run
				// setup shows none.
				if snap.Room.Open && !snap.Room.Starting && (snap.Room.CachedGames > 0 || snap.Room.Setup) && frames >= 3 {
					return nil
				}
			}
		}
	}
}

// kitFrameTrace times each display-loop iteration into the app's frame
// trace and dumps the trace to /tmp on SIGUSR1.
type kitFrameTrace struct {
	app   *App
	trace *frameTrace
}

// startFrameTrace begins recording and returns a stop function. stop
// detaches the sink, drops the signal handler, and waits for an in-progress
// dump to finish. The caller must call it when the display loop returns,
// including when the loop ends without canceling ctx.
func startFrameTrace(ctx context.Context, app *App, dev gfx.Device, painter *gfx.FrameCache, label string) (*kitFrameTrace, func()) {
	trace := newFrameTrace()
	app.mu.Lock()
	app.frameTrace = trace
	kitHost := app.kitHost
	app.mu.Unlock()
	painter.SetListCompareTraceSink(trace.listCompare)
	processStart, _ := keyTraceProcessStart()
	if display, ok := dev.(*gfx.MenuDisplay); ok {
		display.SetTraceSink(trace.present)
	}
	signals := make(chan os.Signal, 1)
	signal.Notify(signals, syscall.SIGUSR1)
	traceCtx, cancel := context.WithCancel(ctx)
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		defer signal.Stop(signals)
		requests := time.NewTicker(250 * time.Millisecond)
		defer requests.Stop()
		for {
			select {
			case <-traceCtx.Done():
				return
			case now := <-requests.C:
				if kitHost && os.Geteuid() == 0 {
					if consumeKeyTraceRequest(keyTraceArmRequest, os.Getpid(), processStart, 0, now) {
						trace.armKeyRouting(now)
						fmt.Fprintf(os.Stderr, "%s: key routing trace armed for one minute\n", label)
					}
					if consumeKeyTraceRequest(keyTraceDumpRequest, os.Getpid(), processStart, 0, now) {
						path, err := trace.dump(os.Getenv("FOGCAST_FRAME_TRACE_DIR"))
						if err != nil {
							fmt.Fprintf(os.Stderr, "%s: frame trace dump failed: %v\n", label, err)
						} else {
							fmt.Fprintf(os.Stderr, "%s: frame trace written to %s\n", label, path)
						}
					}
					app.handleDiagnosticSurroundRequest(os.Getpid(), processStart, 0, now, keyTraceSurroundHoldRequest, keyTraceSurroundReleaseRequest)
				}
			case <-signals:
				path, err := trace.dump(os.Getenv("FOGCAST_FRAME_TRACE_DIR"))
				if err != nil {
					fmt.Fprintf(os.Stderr, "%s: frame trace dump failed: %v\n", label, err)
					continue
				}
				fmt.Fprintf(os.Stderr, "%s: frame trace written to %s\n", label, path)
			}
		}
	}()
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			<-stopped
			if display, ok := dev.(*gfx.MenuDisplay); ok {
				display.SetTraceSink(nil)
			}
			painter.SetListCompareTraceSink(nil)
			app.mu.Lock()
			app.diagnosticSurroundUntil = time.Time{}
			app.diagnosticSurroundSession = hostclient.SessionResult{}
			if app.frameTrace == trace {
				app.frameTrace = nil
			}
			app.mu.Unlock()
		})
	}
	return &kitFrameTrace{app: app, trace: trace}, stop
}

// tick records one rendered loop iteration. started is when this iteration
// began work, which can be later than the ticker's scheduled time. The
// other times bound the poll, Tick, Snapshot and render phases. snap is the
// frame that was drawn.
func (k *kitFrameTrace) tick(started, polled, ticked, snapped, rendered time.Time, seqBefore, seqAfter uint64, snap Snapshot) {
	if k == nil {
		return
	}
	async, update, draw, step := k.app.frameLuaTiming()
	r := frameTraceRecord{
		T: started.UnixMicro(), Kind: "tick",
		PollUS: polled.Sub(started).Microseconds(), TickUS: ticked.Sub(polled).Microseconds(),
		LuaAsyncUS: async.Microseconds(), LuaUpdateUS: update.Microseconds(), LuaDrawUS: draw.Microseconds(), LuaStepUS: step.Microseconds(),
		SnapshotUS: snapped.Sub(ticked).Microseconds(), RenderUS: rendered.Sub(snapped).Microseconds(),
		GridWidth: snap.Screen.Width, GridHeight: snap.Screen.Height, View: traceView(snap),
	}
	if seqAfter != seqBefore {
		r.Queued, r.Seq = true, seqAfter
	}
	k.trace.add(r)
}
