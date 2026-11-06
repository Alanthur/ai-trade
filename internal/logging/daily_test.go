package logging

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestDailyWriter_OneFilePerDayAndPrune(t *testing.T) {
	dir := t.TempDir()
	loc := time.FixedZone("CST", 8*3600)
	today := time.Date(2026, 11, 6, 15, 0, 0, 0, loc)

	for _, d := range []int{0, 1, 2, 3, 5} {
		day := today.AddDate(0, 0, -d).Format("2006-01-02")
		path := filepath.Join(dir, "aitrade-"+day+".log")
		if err := os.WriteFile(path, []byte("old\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	noise := filepath.Join(dir, "other.log")
	if err := os.WriteFile(noise, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}

	cur := today
	w := &DailyWriter{
		dir:        dir,
		prefix:     "aitrade",
		loc:        loc,
		retainDays: 3,
		now:        func() time.Time { return cur },
	}
	if _, err := w.Write([]byte("hello\n")); err != nil {
		t.Fatal(err)
	}
	defer w.Close()

	wantPath := filepath.Join(dir, "aitrade-2026-11-06.log")
	if w.Path() != wantPath {
		t.Fatalf("path=%s want %s", w.Path(), wantPath)
	}
	// After open on Nov 6 retain 3 → cutoff Nov 4; Nov 3 / Nov 1 pruned.
	for _, gone := range []string{"aitrade-2026-11-03.log", "aitrade-2026-11-01.log"} {
		if _, err := os.Stat(filepath.Join(dir, gone)); !os.IsNotExist(err) {
			t.Fatalf("expected %s pruned, err=%v", gone, err)
		}
	}

	cur = today.Add(24 * time.Hour) // Nov 7
	if _, err := w.Write([]byte("after-roll\n")); err != nil {
		t.Fatal(err)
	}
	wantNext := filepath.Join(dir, "aitrade-2026-11-07.log")
	if w.Path() != wantNext {
		t.Fatalf("after roll path=%s want %s", w.Path(), wantNext)
	}
	// Cutoff Nov 5 → Nov 4 also pruned; keep 7/6/5 + noise.
	keep := []string{"aitrade-2026-11-07.log", "aitrade-2026-11-06.log", "aitrade-2026-11-05.log", "other.log"}
	for _, name := range keep {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("missing kept file %s: %v", name, err)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "aitrade-2026-11-04.log")); !os.IsNotExist(err) {
		t.Fatalf("expected aitrade-2026-11-04.log pruned")
	}
}

func TestOpenDaily_CreatesDirAndFile(t *testing.T) {
	root := t.TempDir()
	dir := filepath.Join(root, "logs")
	loc := time.UTC
	w, err := OpenDaily(dir, "aitrade", loc, 3)
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	if _, err := w.Write([]byte("line\n")); err != nil {
		t.Fatal(err)
	}
	day := time.Now().In(loc).Format("2006-01-02")
	info, err := os.Stat(filepath.Join(dir, "aitrade-"+day+".log"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Size() == 0 {
		t.Fatal("expected non-empty log")
	}
}
