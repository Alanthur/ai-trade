package daemon

import (
	"sync"
	"time"
)

// ShutdownTimeout is how long Run waits for goroutines after ctx cancel
// before returning anyway (main may then force-exit).
const ShutdownTimeout = 12 * time.Second

// waitGroupOrTimeout waits for wg or returns false if deadline elapses.
func waitGroupOrTimeout(wg *sync.WaitGroup, d time.Duration) bool {
	done := make(chan struct{})
	go func() {
		wg.Wait()
		close(done)
	}()
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-done:
		return true
	case <-timer.C:
		return false
	}
}
