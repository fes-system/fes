package kitpackages

import (
	"context"
	"errors"
	"io"
	"sort"
	"sync"
	"time"

	"github.com/fes-system/fes/sources/software/corepackage"
)

// ErrStoreUnavailable reports that the durable store could not be opened.
var ErrStoreUnavailable = errors.New("kit packages: durable store unavailable")

// viewLockWait bounds a list, inspect or read that arrives without a
// deadline. The store lock waits until its context ends, and another process
// can hold it for a whole archive install.
var viewLockWait = time.Minute

// viewReopenDelay spaces attempts to open an unavailable durable store.
const viewReopenDelay = 5 * time.Second

// View is the kit's installed packages as the kit host reads them: the
// durable store on FESDATA3, which takes imports, then the image's factory
// packages. A package in both is the same bytes, so it is listed once.
//
// As in mister-agent, an unavailable durable store withholds the factory
// packages too: every call returns ErrStoreUnavailable. The store opens in
// the background, because filesystem checks can be slow. Calls
// made while it opens return ErrStoreUnavailable at once and never wait for
// it. A failed open is retried at most every viewReopenDelay, so a host that
// starts before FESDATA3 is ready recovers without a restart.
type View struct {
	open    func(context.Context) (*Store, error)
	factory *Factory
	now     func() time.Time
	ctx     context.Context
	cancel  context.CancelFunc

	mu      sync.Mutex
	durable *Store
	opening bool
	openErr error
	retryAt time.Time
	closed  bool
}

// NewView starts opening the durable store with open.
func NewView(open func(context.Context) (*Store, error), factory *Factory) *View {
	ctx, cancel := context.WithCancel(context.Background())
	v := &View{open: open, factory: factory, now: time.Now, ctx: ctx, cancel: cancel}
	_, _ = v.store()
	return v
}

// Close cancels an in-flight background open and prevents further retries.
// A filesystem operation already in progress must return before its caller
// can observe cancellation; Close does not wait for a blocked syscall.
func (v *View) Close() {
	v.mu.Lock()
	defer v.mu.Unlock()
	v.closed = true
	if v.cancel != nil {
		v.cancel()
	}
}

// store returns the open durable store, or ErrStoreUnavailable joined with
// the last open error while it is opening or after an open failed.
func (v *View) store() (*Store, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if v.closed {
		return nil, errors.Join(ErrStoreUnavailable, context.Canceled)
	}
	if v.durable != nil {
		return v.durable, nil
	}
	if !v.opening && !v.now().Before(v.retryAt) {
		v.opening = true
		go v.openInBackground()
	}
	if v.openErr != nil {
		return nil, errors.Join(ErrStoreUnavailable, v.openErr)
	}
	return nil, ErrStoreUnavailable
}

func (v *View) openInBackground() {
	store, err := v.open(v.ctx)
	if err == nil && store == nil {
		err = errors.New("kit packages: open returned no store")
	}
	v.mu.Lock()
	defer v.mu.Unlock()
	v.opening = false
	if v.closed {
		return
	}
	if err != nil {
		v.openErr = err
		v.retryAt = v.now().Add(viewReopenDelay)
		return
	}
	v.durable, v.openErr = store, nil
}

// Import uses the caller's context without a viewLockWait deadline, so slow
// uploads can complete. Store.Install reads and validates the archive before
// taking the shared store lock, then checks selected data and publishes under it.
func (v *View) Import(ctx context.Context, length int64, reader io.Reader) (corepackage.Inspection, bool, error) {
	store, err := v.store()
	if err != nil {
		return corepackage.Inspection{}, false, err
	}
	if reader == nil {
		return store.Install(ctx, length, nil)
	}
	body := &requestBodyReader{reader: reader}
	inspection, created, err := store.Install(ctx, length, body)
	if err != nil && !errors.Is(err, ErrInvalidPackage) && !errors.Is(err, ErrInvalidPackageID) {
		if body.err != nil && errors.Is(err, body.err) {
			return inspection, created, err
		}
		err = errors.Join(ErrStoreUnavailable, err)
	}
	return inspection, created, err
}

type requestBodyReader struct {
	reader io.Reader
	err    error
}

func (r *requestBodyReader) Read(p []byte) (int, error) {
	n, err := r.reader.Read(p)
	if err != nil && !errors.Is(err, io.EOF) {
		r.err = err
	}
	return n, err
}

func (v *View) List(ctx context.Context) ([]corepackage.Inspection, error) {
	store, err := v.store()
	if err != nil {
		return nil, err
	}
	ctx, cancel := boundedContext(ctx)
	defer cancel()
	durable, err := store.List(ctx)
	if err != nil {
		if !errors.Is(err, ErrInvalidPackage) && !errors.Is(err, ErrInvalidPackageID) {
			err = errors.Join(ErrStoreUnavailable, err)
		}
		return nil, err
	}
	factory, err := v.factory.List(ctx)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(durable))
	result := make([]corepackage.Inspection, 0, len(durable)+len(factory))
	for _, inspection := range durable {
		seen[inspection.PackageID] = struct{}{}
		result = append(result, inspection)
	}
	for _, inspection := range factory {
		if _, ok := seen[inspection.PackageID]; !ok {
			result = append(result, inspection)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].PackageID < result[j].PackageID })
	return result, nil
}

func (v *View) Inspect(ctx context.Context, id string) (corepackage.Inspection, error) {
	store, err := v.store()
	if err != nil {
		return corepackage.Inspection{}, err
	}
	ctx, cancel := boundedContext(ctx)
	defer cancel()
	inspection, err := store.Inspect(ctx, id)
	if errors.Is(err, ErrPackageNotFound) {
		return v.factory.Inspect(ctx, id)
	}
	if err != nil && !errors.Is(err, ErrInvalidPackage) && !errors.Is(err, ErrInvalidPackageID) {
		err = errors.Join(ErrStoreUnavailable, err)
	}
	return inspection, err
}

func (v *View) Read(ctx context.Context, id string) (corepackage.Inspection, []byte, error) {
	store, err := v.store()
	if err != nil {
		return corepackage.Inspection{}, nil, err
	}
	ctx, cancel := boundedContext(ctx)
	defer cancel()
	inspection, data, err := store.ReadCached(ctx, id)
	if errors.Is(err, ErrPackageNotFound) {
		return v.factory.Read(ctx, id)
	}
	if err != nil && !errors.Is(err, ErrInvalidPackage) && !errors.Is(err, ErrInvalidPackageID) {
		err = errors.Join(ErrStoreUnavailable, err)
	}
	return inspection, data, err
}

func boundedContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if _, ok := ctx.Deadline(); ok {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, viewLockWait)
}
