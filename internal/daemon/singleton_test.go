package daemon

import (
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func TestAcquireDaemonLockRefuseLiveHolder(t *testing.T) {
	dir := t.TempDir()
	// Same-PID re-acquire is allowed (restart/reload); refuse only a *different* live PID.
	foreign := os.Getppid()
	if foreign <= 0 || foreign == os.Getpid() || !processAlive(foreign) {
		t.Skip("no distinct live parent pid to simulate foreign holder")
	}
	path := filepath.Join(dir, daemonLockFileName)
	body := "pid=" + strconv.Itoa(foreign) + "\nconfig=foreign.yaml\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := AcquireDaemonLock(dir, "configs/b.yaml"); err == nil {
		t.Fatal("expected acquire to refuse while foreign pid holds lock")
	}
}

func TestAcquireDaemonLockReplacesStalePID(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, daemonLockFileName)
	// PID 1 is almost never our test process; on Windows OpenProcess(1) may fail → stale.
	if err := os.WriteFile(path, []byte("pid=1\nconfig=stale.yaml\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// If pid 1 happens to be alive (rare on Windows for our OpenProcess check), skip.
	if processAlive(1) {
		t.Skip("pid 1 is alive on this host; cannot assert stale replace")
	}
	lock, err := AcquireDaemonLock(dir, "configs/fresh.yaml")
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Release()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	pid, cfg := parseDaemonLock(string(raw))
	if pid != os.Getpid() || cfg != "configs/fresh.yaml" {
		t.Fatalf("lock body pid=%d cfg=%q", pid, cfg)
	}
}

func TestParseDaemonLock(t *testing.T) {
	pid, cfg := parseDaemonLock("pid=9080\nconfig=configs/default.yaml\n")
	if pid != 9080 || cfg != "configs/default.yaml" {
		t.Fatalf("got pid=%d cfg=%q", pid, cfg)
	}
	pid, _ = parseDaemonLock("12345\n")
	if pid != 12345 {
		t.Fatalf("legacy pid got %d", pid)
	}
}
