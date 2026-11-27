package stratscore

import (
	"os"
	"path/filepath"
	"testing"
)

func TestDelta(t *testing.T) {
	cases := []struct {
		pnl  float64
		want int
	}{
		{0, 0},
		{0.01, 1},
		{10, 1},
		{10.01, 2},
		{20, 2},
		{20.1, 3},
		{-5, -1},
		{-10, -1},
		{-10.01, -2},
		{-25, -3},
	}
	for _, tc := range cases {
		if got := Delta(tc.pnl); got != tc.want {
			t.Fatalf("Delta(%v)=%d want %d", tc.pnl, got, tc.want)
		}
	}
}

func TestStorePersistAcrossLoad(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, fileName)
	s, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Ensure([]string{"tick_momentum", "supertrend"}); err != nil {
		t.Fatal(err)
	}
	if _, total, err := s.Apply("tick_momentum", -12.5); err != nil || total != -2 {
		t.Fatalf("apply loss: total=%d err=%v", total, err)
	}
	if _, total, err := s.Apply("supertrend", 21); err != nil || total != 3 {
		t.Fatalf("apply win: total=%d err=%v", total, err)
	}

	s2, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Get("tick_momentum") != -2 || s2.Get("supertrend") != 3 {
		t.Fatalf("reload scores=%v", s2.Snapshot())
	}
	if _, err := os.Stat(path); err != nil {
		t.Fatal(err)
	}
}
