//go:build linux || darwin

package singbox

import (
	"os"
	"path/filepath"
	"sync"
	"syscall"
)

var localMu sync.Mutex

// AcquireConfigLock serializes DB-to-runtime config changes across processes via flock.
func AcquireConfigLock(dataRoot string) (func(), error) {
	localMu.Lock()
	lockPath := filepath.Join(dataRoot, "web", "apply.lock")
	if err := os.MkdirAll(filepath.Dir(lockPath), 0o700); err != nil {
		localMu.Unlock()
		return nil, err
	}
	f, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		localMu.Unlock()
		return nil, err
	}
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX); err != nil {
		_ = f.Close()
		localMu.Unlock()
		return nil, err
	}
	return func() {
		_ = syscall.Flock(int(f.Fd()), syscall.LOCK_UN)
		_ = f.Close()
		localMu.Unlock()
	}, nil
}
