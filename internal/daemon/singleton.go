package daemon

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const daemonLockFileName = "aitrade.daemon.lock"

// DaemonLock holds an exclusive pidfile for a single -config daemon.
type DaemonLock struct {
	path string
}

// AcquireDaemonLock refuses a second aitrade -config daemon when a live holder
// already owns data/aitrade.daemon.lock. Stale locks (dead PID) are replaced.
// release must be called on clean shutdown (best-effort remove).
func AcquireDaemonLock(dataDir, configPath string) (lock *DaemonLock, err error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("daemon lock dir: %w", err)
	}
	path := filepath.Join(dataDir, daemonLockFileName)
	selfPID := os.Getpid()

	if raw, readErr := os.ReadFile(path); readErr == nil {
		holderPID, holderCfg := parseDaemonLock(string(raw))
		if holderPID > 0 && holderPID != selfPID && processAlive(holderPID) {
			return nil, fmt.Errorf(
				"another aitrade daemon is already running (pid=%d config=%s lock=%s); refuse second -config start",
				holderPID, holderCfg, path,
			)
		}
	}

	body := fmt.Sprintf("pid=%d\nconfig=%s\nstarted=%s\n",
		selfPID, configPath, time.Now().Format(time.RFC3339))
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		return nil, fmt.Errorf("daemon lock write: %w", err)
	}

	// Re-read: detect a narrow race where another process overwrote after us.
	if raw, readErr := os.ReadFile(path); readErr == nil {
		holderPID, _ := parseDaemonLock(string(raw))
		if holderPID > 0 && holderPID != selfPID && processAlive(holderPID) {
			return nil, fmt.Errorf(
				"another aitrade daemon won the lock race (pid=%d lock=%s); refuse second -config start",
				holderPID, path,
			)
		}
	}

	return &DaemonLock{path: path}, nil
}

// Release removes the pidfile when it still names this process.
func (l *DaemonLock) Release() {
	if l == nil || l.path == "" {
		return
	}
	raw, err := os.ReadFile(l.path)
	if err != nil {
		return
	}
	holderPID, _ := parseDaemonLock(string(raw))
	if holderPID != 0 && holderPID != os.Getpid() {
		return
	}
	_ = os.Remove(l.path)
}

func parseDaemonLock(body string) (pid int, config string) {
	for _, line := range strings.Split(body, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "pid=") {
			pid, _ = strconv.Atoi(strings.TrimSpace(strings.TrimPrefix(line, "pid=")))
		}
		if strings.HasPrefix(line, "config=") {
			config = strings.TrimSpace(strings.TrimPrefix(line, "config="))
		}
	}
	// Legacy: bare integer pidfile.
	if pid == 0 {
		if n, err := strconv.Atoi(strings.TrimSpace(body)); err == nil {
			pid = n
		}
	}
	return pid, config
}
