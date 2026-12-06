//go:build unix

package catalogpublish

import (
	"errors"
	"os"
	"path/filepath"
	"sync"

	"golang.org/x/sys/unix"
)

var (
	localLockMu sync.Mutex
	localLocks  = make(map[string]*sync.Mutex)
)

// lockPublish serializes publications targeting genRoot across goroutines in
// this process and across concurrent publisher processes on POSIX hosts.
func lockPublish(genRoot string) (func(), error) {
	if err := os.MkdirAll(genRoot, 0o755); err != nil {
		return nil, err
	}
	absRoot, err := filepath.Abs(filepath.Clean(genRoot))
	if err != nil {
		return nil, err
	}
	if resolved, err := filepath.EvalSymlinks(absRoot); err == nil {
		absRoot = resolved
	}

	// unix.Flock locks per open file description across processes, while an
	// in-process mutex also keeps goroutines strictly ordered cleanly.
	localLockMu.Lock()
	pm := localLocks[absRoot]
	if pm == nil {
		pm = &sync.Mutex{}
		localLocks[absRoot] = pm
	}
	localLockMu.Unlock()
	pm.Lock()

	f, err := os.OpenFile(filepath.Join(absRoot, ".publish.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		pm.Unlock()
		return nil, err
	}
	for {
		err = unix.Flock(int(f.Fd()), unix.LOCK_EX)
		if !errors.Is(err, unix.EINTR) {
			break
		}
	}
	if err != nil {
		_ = f.Close()
		pm.Unlock()
		return nil, err
	}
	return func() {
		_ = unix.Flock(int(f.Fd()), unix.LOCK_UN)
		_ = f.Close()
		pm.Unlock()
	}, nil
}
