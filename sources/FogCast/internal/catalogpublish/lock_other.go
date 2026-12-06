//go:build !unix

package catalogpublish

import (
	"os"
	"path/filepath"
	"sync"
)

var (
	localLockMu sync.Mutex
	localLocks  = make(map[string]*sync.Mutex)
)

func lockPublish(genRoot string) (func(), error) {
	if err := os.MkdirAll(genRoot, 0o755); err != nil {
		return nil, err
	}
	absRoot, err := filepath.Abs(filepath.Clean(genRoot))
	if err != nil {
		return nil, err
	}
	localLockMu.Lock()
	pm := localLocks[absRoot]
	if pm == nil {
		pm = &sync.Mutex{}
		localLocks[absRoot] = pm
	}
	localLockMu.Unlock()
	pm.Lock()
	return pm.Unlock, nil
}
