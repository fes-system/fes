// SPDX-License-Identifier: GPL-3.0-or-later
package nativefabric

import (
	"context"
	"errors"
	stdimage "image"
	"math"
	"runtime"
	"sync"
	"time"
	"unsafe"

	"github.com/fes-system/fes/platform/de25runtime/computer"
	"github.com/fes-system/fes/platform/de25runtime/fabricmodel"
	"github.com/fes-system/fes/platform/embedded/fesos/maccontrol"
	"github.com/fes-system/fes/platform/embedded/fesos/gic"
	"github.com/fes-system/fes/platform/embedded/fesos/packagestore"
	"github.com/fes-system/fes/platform/de25runtime/runtimeadmission"
	"github.com/fes-system/fes/platform/embedded/fesos/scanout"
	"github.com/fes-system/fes/platform/embedded/fesos/smp"
)

// ProgramMenuOptions belongs to trusted board startup, not a launch request.
// Request names retained menu assets; an omitted ID selects the compiled menu.
// The complete uncached arena remains owned until reboot, including failures.
type ProgramMenuOptions struct {
	// NetworkInMenuOnly confines MAC grants to a published MENU. Core GP
	// access requires its original all-masters-contained bridge snapshot.
	NetworkInMenuOnly bool
	// The optional C64 scope is selected by the trusted build and uses the
	// retained real driver receipt. A package cannot request it at runtime.
	C64NetworkPackageID string
	C64MACReceipt       func() (maccontrol.Receipt, bool)
	// StandardMACReceipt enables SMMU-scoped MAC grants during standard
	// DE25 shared-shell cores when NetworkInMenuOnly is enabled.
	StandardMACReceipt  func() (maccontrol.Receipt, bool)
	Request             packagestore.Request
	Reserve             func([]byte) (*Region, error)
	WorkerPool          *smp.Pool
	GIC                 *gic.Controller
	BandConverter       scanout.RGBABandConverter
	// SkipArenaReadback skips per-frame uncached DDR readback and shadow mirror
	// writes for production Tenfoot scanout while retaining bridge, region,
	// memory-barrier and FPGA-status checks. Diagnostic callers leave it false.
	SkipArenaReadback   bool
	Limits              scanout.MenuLimits
	// Observe must be bounded and must not reenter service operations. Its
	// failure retires the owner; observations cannot authorize any transition.
	Observe func(ProgramMenuObservation) error
}

type programServiceMenu struct {
	c64NetworkPackageID                   string
	c64MACReceipt                         func() (maccontrol.Receipt, bool)
	standardMACReceipt                    func() (maccontrol.Receipt, bool)
	networkInMenuOnly                     bool
	request                               packagestore.Request
	reserve                               func([]byte) (*Region, error)
	bandConverter                         scanout.RGBABandConverter
	skipArenaReadback                     bool
	limits                                scanout.MenuLimits
	plan                                  *StoredConfigurationPlan
	transfer                              *ConfigurationTransfer
	session                               *MenuSession
	returned                              *MenuSession
	frame                                 *stdimage.RGBA
	observe                               func(ProgramMenuObservation) error
	index                                 uint64
	reserved, closed, presentationClaimed bool
}

// NewProgramServiceWithMenu opens and presents an initial frame before Ready.
// Catalog reads must precede construction: Ready now owns an active menu and
// contained SD. Launch/Return perform all menu/core/SD transitions internally.
// As with NewProgramService, keep a returned service rooted after any error.
func NewProgramServiceWithMenu(ctx context.Context, loader *ProgramLoader, store *packagestore.Store,
	reserve func([]byte) (*Region, error), limits computer.Limits, options ProgramMenuOptions) (*ProgramService, error) {
	if ctx == nil || loader == nil || loader.menu == nil || options.Reserve == nil || options.Limits.Validate() != nil {
		return nil, errors.New("native program menu: compiled companion and bounded platform hooks required")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if (options.C64NetworkPackageID != "") != (options.C64MACReceipt != nil) ||
		options.C64MACReceipt != nil && (!options.NetworkInMenuOnly || !nonzeroDigest(options.C64NetworkPackageID)) ||
		options.StandardMACReceipt != nil && !options.NetworkInMenuOnly {
		return nil, errors.New("native C64: compiled package and board MAC receipt required together")
	}
	options.Request.Sources = append([]packagestore.Source(nil), options.Request.Sources...)
	options.Request.Parts = append([]packagestore.Part(nil), options.Request.Parts...)
	if options.Request.PackageID == "" {
		options.Request.PackageID = loader.menu.context.PackageID
	}
	s, err := NewProgramService(loader, store, reserve, limits)
	if err != nil {
		return s, err
	}
	p := s.state
	p.workerPool = options.WorkerPool
	p.gic = options.GIC
	p.menu = &programServiceMenu{networkInMenuOnly: options.NetworkInMenuOnly, c64NetworkPackageID: options.C64NetworkPackageID, c64MACReceipt: options.C64MACReceipt, standardMACReceipt: options.StandardMACReceipt, request: options.Request, reserve: options.Reserve, bandConverter: options.BandConverter, skipArenaReadback: options.SkipArenaReadback, limits: options.Limits, observe: options.Observe,
		frame: stdimage.NewRGBA(stdimage.Rect(0, 0, 1280, 720))}
	p.operation.Lock()
	defer p.operation.Unlock()
	view := s.Status()
	view.State = ProgramLoading
	p.publish(view)
	if err := p.loadMenu(ctx); err != nil {
		return s, p.fail(err)
	}
	view.State = ProgramReady
	p.publish(view)
	return s, nil
}

func (m *programServiceMenu) scopedMACReceipt(id fabricmodel.PackageIdentity) (func() (maccontrol.Receipt, bool), bool) {
	if m == nil {
		return nil, false
	}
	if m.c64MACReceipt != nil && id.CoreID == "fes.c64" && id.ProgrammingProfile == c64Profile && id.PackageID == m.c64NetworkPackageID {
		return m.c64MACReceipt, true
	}
	if m.standardMACReceipt != nil && (id.ProgrammingProfile == de25StandardProfile || id.ProgrammingProfile == de25MisterShellProfile || id.ProgrammingProfile == runtimeadmission.DE25CoreV2Profile) {
		return m.standardMACReceipt, true
	}
	return nil, false
}

func (p *programService) loadMenu(ctx context.Context) error {
	m := p.menu
	if m == nil || m.index == math.MaxUint64 || (m.session != nil && !m.closed) {
		return ErrProgramSession
	}
	unlockStorage := p.lockSharedStorage()
	defer unlockStorage()
	if err := p.checkpointPreferences(ctx); err != nil {
		return err
	}
	selection, err := p.store.Retain(ctx, m.request)
	if err != nil {
		return err
	}
	plan, err := p.loader.Preflight(selection)
	if err != nil {
		return err
	}
	if plan.state == nil || plan.state.program == nil || plan.state.program.role != programRoleMenu {
		return errors.New("native program menu: internal request is not a menu")
	}
	m.plan = plan
	handoff, err := p.store.Contain(selection)
	if err != nil {
		return err
	}
	if !m.reserved {
		if _, err = p.loader.ReserveMenuMemory(m.reserve); err != nil {
			return err
		}
		m.reserved = true
	}
	m.transfer, err = p.newTransfer(plan, handoff)
	if err != nil {
		return err
	}
	if err = p.configureTransfer(ctx, m.transfer); err != nil {
		return err
	}
	m.session, err = p.loader.openMenu(ctx, context.Background(), m.transfer, m.limits, m.bandConverter, m.skipArenaReadback)
	m.closed = false
	if err != nil {
		return err
	}
	m.index++
	if _, err = m.session.PresentFrame(ctx, m.frame); err != nil {
		return err
	}
	if err = p.observeMenu(nil); err != nil {
		return err
	}
	if p.store.Shared() {
		return p.store.Resume()
	}
	return nil
}

func (p *programService) restoreMenu() error {
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Second)
	defer cancel()
	return p.loadMenu(ctx)
}

func (p *programService) closeMenu(resume bool) error {
	m := p.menu
	if m == nil || m.session == nil || m.closed {
		return ErrProgramSession
	}
	m.closed = true
	returned, err := m.session.Close()
	if err != nil {
		return err
	}
	if err = p.observeMenu(&returned); err != nil {
		return err
	}
	if !resume {
		return nil
	}
	if p.store.Shared() {
		active, err := p.store.ActiveReceipt()
		if err != nil || !active.Shared || active.Owner != returned.After.Owner {
			return errors.Join(err, errors.New("native program menu: shared storage lost its owned return"))
		}
		p.rearm = true
		m.returned = m.session
		return nil
	}
	if err = m.session.ResumeStorageAfterReturn(); err != nil {
		return err
	}
	active, err := p.store.ActiveReceipt()
	if err != nil || active.Owner != returned.After.Owner || returned.After.Generation > math.MaxUint64-2 ||
		active.Generation != returned.After.Generation+2 {
		return errors.Join(err, errors.New("native program menu: storage lost its owned return"))
	}
	p.rearm = true
	m.returned = m.session
	return nil
}

// A menu return carries the pinned arena and original store identity through
// the next transfer, including restoring the menu after content rejection.
func (p *programService) newTransfer(plan *StoredConfigurationPlan, handoff *packagestore.Handoff) (*ConfigurationTransfer, error) {
	var transfer *ConfigurationTransfer
	var err error
	if p.menu != nil && p.menu.returned != nil {
		returned := p.menu.returned
		p.menu.returned = nil
		transfer, _, err = returned.NewStoredReconfigurationTransfer(plan, handoff, p.reserve)
	} else if p.rearm {
		transfer, _, err = plan.NewReconfigurationTransfer(handoff, p.reserve)
	} else {
		transfer, _, err = plan.NewTransfer(handoff, p.reserve)
	}
	return transfer, err
}

// BeginBulkTransfer suppresses redundant MENU framebuffer submissions while a
// bulk network upload or shared-storage write is active. FPGA FMS1 continues
// scanning out the last presented frame at 60 Hz without CPU/A76 DDR write
// contention. The returned release function is idempotent.
func (s *ProgramService) BeginBulkTransfer() func() {
	if s == nil || s.state == nil {
		return func() {}
	}
	p := s.state
	p.presentMu.Lock()
	p.bulkTransfers++
	wait := p.presentDone
	p.presentMu.Unlock()
	if wait != nil {
		<-wait
	}
	return sync.OnceFunc(func() {
		p.presentMu.Lock()
		p.bulkTransfers--
		p.presentMu.Unlock()
	})
}

// PresentMenu consumes only completed launcher frames. Busy/loading/running
// transitions keep the previous launcher cache and perform no scanout I/O.
func (s *ProgramService) PresentMenu(ctx context.Context, frame *stdimage.RGBA) error {
	return s.presentMenu(ctx, frame, nil)
}

func (s *ProgramService) presentMenu(ctx context.Context, frame *stdimage.RGBA, serviceInput func(context.Context) error) error {
	if s == nil || s.state == nil || ctx == nil {
		return ErrProgramSession
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	p := s.state
	p.presentMu.Lock()
	if p.presentWaiters > 0 {
		p.presentMu.Unlock()
		runtime.Gosched()
		return nil
	}
	if p.bulkTransfers > 0 {
		p.presentMu.Unlock()
		timer := time.NewTimer(2 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
			return nil
		}
	}
	if !p.operation.TryLock() {
		p.presentMu.Unlock()
		runtime.Gosched()
		return nil
	}
	done := make(chan struct{})
	p.presentDone = done
	p.presentMu.Unlock()
	defer func() {
		p.presentMu.Lock()
		p.presentDone = nil
		p.operation.Unlock()
		waiters := p.presentWaiters > 0
		p.presentMu.Unlock()
		close(done)
		if waiters {
			runtime.Gosched()
		}
	}()
	view := s.Status()
	if view.State == ProgramRebootRequired || view.State == ProgramParked {
		return view.retiredError()
	}
	if p.menu == nil {
		return ErrProgramSession
	}
	if view.State != ProgramReady {
		return nil
	}
	p.recordLoadingMenuFrame(frame)
	if p.prShellActive {
		if err := p.presentPRShellMenuFrame(ctx, frame); err != nil {
			return p.fail(err)
		}
		return nil
	}
	if frame == nil || frame.Bounds() != stdimage.Rect(0, 0, 1280, 720) || frame.Stride != 5120 ||
		len(frame.Pix) < 5120*720 {
		return errors.New("native program menu: complete tightly packed 1280x720 frame required")
	}
	if serviceInput == nil {
		if copier, ok := p.menu.bandConverter.(interface {
			CopyBytes(dst, src uintptr, n int) error
		}); ok {
			err := copier.CopyBytes(
				uintptr(unsafe.Pointer(&p.menu.frame.Pix[0])),
				uintptr(unsafe.Pointer(&frame.Pix[0])),
				5120*720,
			)
			runtime.KeepAlive(p.menu.frame.Pix)
			runtime.KeepAlive(frame.Pix)
			if err != nil {
				return p.fail(err)
			}
		} else {
			copy(p.menu.frame.Pix, frame.Pix[:5120*720])
		}
	} else {
		for row := 0; row < 720; row++ {
			if row%4 == 0 {
				if err := serviceInput(ctx); err != nil {
					return p.fail(err)
				}
			}
			copy(p.menu.frame.Pix[row*5120:(row+1)*5120], frame.Pix[row*frame.Stride:row*frame.Stride+5120])
		}
	}
	if p.menu.session == nil || p.menu.closed {
		return p.fail(ErrProgramSession)
	}
	if _, err := p.menu.session.presentFrame(ctx, p.menu.frame, serviceInput); err != nil {
		return p.fail(err)
	}
	if err := p.observeMenu(nil); err != nil {
		return p.fail(err)
	}
	return nil
}

// ParkMenu is final application shutdown from a displayed Ready menu. It
// independently closes once and leaves SD contained, with no later launch.
func (s *ProgramService) ParkMenu(ctx context.Context) error {
	return s.ParkMenuWithStorage(ctx, nil)
}

// RunWithStorage executes action while SD storage is active across a temporary
// MENU closure (or directly when shared storage is active), restoring MENU and
// resuming network before returning.
func (s *ProgramService) RunWithStorage(ctx context.Context, action func(context.Context) error) (result error) {
	if s == nil || s.state == nil || ctx == nil || action == nil {
		return ErrProgramSession
	}
	if s.state.store != nil && s.state.store.Shared() {
		if err := ctx.Err(); err != nil {
			return err
		}
		releaseBulk := s.BeginBulkTransfer()
		defer releaseBulk()
		p := s.state
		p.storageMu.Lock()
		view := s.Status()
		if view.State == ProgramRebootRequired || view.State == ProgramParked {
			p.storageMu.Unlock()
			return view.retiredError()
		}
		if view.State != ProgramReady && view.State != ProgramRunning {
			p.storageMu.Unlock()
			return ErrProgramSession
		}
		_, storageErr := p.store.ActiveReceipt()
		if storageErr == nil {
			result = action(ctx)
			_, storageErr = p.store.ActiveReceipt()
		}
		p.storageMu.Unlock()
		if storageErr != nil {
			p.operation.Lock()
			defer p.operation.Unlock()
			if cur := s.Status(); cur.State == ProgramRebootRequired {
				return errors.Join(ErrProgramRetired, result, storageErr)
			}
			return p.fail(errors.Join(result, storageErr))
		}
		return result
	}
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if view.State != ProgramReady || p.prShellActive || view.Generation >= math.MaxUint64-1 {
		return ErrProgramSession
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	view.State = ProgramLoading
	view.Error = ""
	p.publish(view)
	if p.menu != nil {
		if err = p.closeMenu(true); err != nil {
			return p.fail(err)
		}
	}
	view.Generation++
	p.publish(view)
	err = action(ctx)
	if _, storageErr := p.store.ActiveReceipt(); storageErr != nil {
		return p.fail(errors.Join(err, storageErr))
	}
	if p.menu != nil {
		if restoreErr := p.restoreMenu(); restoreErr != nil {
			return p.fail(errors.Join(err, restoreErr))
		}
	}
	view.State = ProgramReady
	if err != nil {
		view.Error = err.Error()
	}
	p.publish(view)
	return err
}

// ParkMenuWithStorage shuts down the displayed Ready menu and, when action is
// non-nil, executes action with SD cleanly resumed across the MENU closure
// (or still active in shared mode) before quiescing SD.
func (s *ProgramService) ParkMenuWithStorage(ctx context.Context, action func(context.Context) error) (result error) {
	p, view, err := s.begin(ctx)
	if err != nil {
		return err
	}
	defer p.operation.Unlock()
	if p.menu == nil || view.State != ProgramReady || view.Generation == math.MaxUint64 {
		return ErrProgramSession
	}
	if err := p.pauseNetwork(ctx); err != nil {
		return err
	}
	defer p.finishNetwork(&result)
	p.preferences.seal(nil)
	checkpoint := false
	if p.preferences != nil {
		state := p.preferences.PreferenceSaveState()
		checkpoint = state.Pending && !state.Failed
	}
	needSD := checkpoint || action != nil
	shared := p.store.Shared()
	if err := p.closeMenu(!shared && needSD); err != nil {
		return p.fail(err)
	}
	if shared || needSD {
		unlockStorage := p.lockSharedStorage()
		defer unlockStorage()
		var err error
		if checkpoint {
			write, cancel := context.WithTimeout(ctx, 100*time.Second)
			err = p.checkpointPreferences(write)
			cancel()
		}
		if err == nil && action != nil {
			err = action(ctx)
		}
		if _, activeErr := p.store.ActiveReceipt(); activeErr != nil {
			err = errors.Join(err, activeErr)
		}
		err = errors.Join(err, p.store.Quiesce())
		if err != nil {
			return p.fail(err)
		}
	}
	view.State = ProgramParked
	view.Generation++
	p.publish(view)
	return nil
}

// Retire is an unrecoverable frontend failure. Wait for any accepted owned
// transition to finish, then close known sessions once, without resuming SD.
func (s *ProgramService) Retire(cause error) error {
	if s == nil || s.state == nil || cause == nil {
		return ErrProgramSession
	}
	p := s.state
	p.operation.Lock()
	defer p.operation.Unlock()
	if view := s.Status(); view.State == ProgramRebootRequired {
		return errors.Join(view.retiredError(), cause)
	}
	return p.fail(cause)
}
