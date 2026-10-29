package daemon

import (
	"sync"
	"testing"
	"time"
)

func TestWaitGroupOrTimeout_Done(t *testing.T) {
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		time.Sleep(20 * time.Millisecond)
		wg.Done()
	}()
	if !waitGroupOrTimeout(&wg, time.Second) {
		t.Fatal("expected wait to complete before timeout")
	}
}

func TestWaitGroupOrTimeout_Timeout(t *testing.T) {
	var wg sync.WaitGroup
	wg.Add(1) // never Done
	start := time.Now()
	ok := waitGroupOrTimeout(&wg, 50*time.Millisecond)
	elapsed := time.Since(start)
	if ok {
		t.Fatal("expected timeout")
	}
	if elapsed < 40*time.Millisecond {
		t.Fatalf("returned too early: %v", elapsed)
	}
	wg.Done() // unblock the waiter goroutine
}
