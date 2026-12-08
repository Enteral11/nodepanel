//go:build !linux && !darwin

package singbox

import "sync"

var localMu sync.Mutex

// AcquireConfigLock serializes config changes in-process on Windows.
func AcquireConfigLock(_ string) (func(), error) {
	localMu.Lock()
	return func() { localMu.Unlock() }, nil
}
