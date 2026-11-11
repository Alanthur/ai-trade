package usstock

import (
	"testing"
	"time"
)

func TestMinutesSinceRTHOpen(t *testing.T) {
	loc, err := NewYorkLocation()
	if err != nil {
		t.Fatal(err)
	}
	// Pick a known weekday: 2026-11-11 is Wednesday.
	open := time.Date(2026, 11, 11, 9, 30, 0, 0, loc)
	mins, ok := MinutesSinceRTHOpen(open)
	if !ok || mins < -0.01 || mins > 0.01 {
		t.Fatalf("at open got mins=%v ok=%v", mins, ok)
	}
	at945 := open.Add(15 * time.Minute)
	mins, ok = MinutesSinceRTHOpen(at945)
	if !ok || mins < 14.9 || mins > 15.1 {
		t.Fatalf("09:45 got mins=%v ok=%v", mins, ok)
	}
	sat := time.Date(2026, 11, 14, 10, 0, 0, 0, loc)
	if _, ok := MinutesSinceRTHOpen(sat); ok {
		t.Fatal("Saturday must be !ok")
	}
	if !IsRegularSession(at945) {
		t.Fatal("09:45 Wed should be RTH")
	}
	if IsRegularSession(sat) {
		t.Fatal("Saturday not RTH")
	}
}
