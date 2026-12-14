package activity

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"
)

func TestPath(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		session string
		ok      bool
	}{
		{"5814cba7-efaa-576b-811b-72b13e80023e", true},
		{"m-abc_1.2", true},
		{"console", true},
		{"COM", true},
		{"", false},
		{".hidden", false},
		{"../x", false},
		{"a/b", false},
		{string(make([]byte, 129)), false},
		{"CON", false},
		{"nul", false},
		{"Nul.txt", false},
		{"com1", false},
		{"LPT9.x", false},
		{"conout$", false},
	} {
		_, err := Path("/data", tc.session)
		if (err == nil) != tc.ok {
			t.Errorf("Path(%q): err %v, want ok %v", tc.session, err, tc.ok)
		}
	}
	if _, err := Path("", "s"); err == nil {
		t.Error("Path with no data directory: no error")
	}
}

func TestTouchAndLast(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if _, ok := Last(dir, "s1", t0); ok {
		t.Fatal("Last found a heartbeat never touched")
	}
	if err := Touch(dir, "s1", t0); err != nil {
		t.Fatal(err)
	}
	got, ok := Last(dir, "s1", t0.Add(time.Minute))
	if !ok || !got.Equal(t0) {
		t.Fatalf("Last = %v, %v; want %v, true", got, ok, t0)
	}
	t1 := t0.Add(5 * time.Minute)
	if err := Touch(dir, "s1", t1); err != nil {
		t.Fatal(err)
	}
	if got, _ := Last(dir, "s1", t1.Add(time.Minute)); !got.Equal(t1) {
		t.Fatalf("Last after a second touch = %v, want %v", got, t1)
	}
	if runtime.GOOS != "windows" {
		p, _ := Path(dir, "s1")
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if m := fi.Mode().Perm(); m != 0o600 {
			t.Errorf("heartbeat mode %o, want 600", m)
		}
		di, err := os.Stat(Dir(dir))
		if err != nil {
			t.Fatal(err)
		}
		if m := di.Mode().Perm(); m != 0o700 {
			t.Errorf("directory mode %o, want 700", m)
		}
	}
}

// Mark sets the time of a heartbeat that is there, and creates none.
func TestMark(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	t0 := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if err := Mark(dir, "s1", t0); err == nil {
		t.Error("Mark of no heartbeat: no error")
	}
	if _, ok := Last(dir, "s1", t0); ok {
		t.Fatal("Mark created a heartbeat")
	}
	if err := Touch(dir, "s1", t0); err != nil {
		t.Fatal(err)
	}
	t1 := t0.Add(time.Hour)
	if err := Mark(dir, "s1", t1); err != nil {
		t.Fatal(err)
	}
	if got, _ := Last(dir, "s1", t1); !got.Equal(t1) {
		t.Errorf("Last after Mark = %v, want %v", got, t1)
	}
}

// A heartbeat dated after now, from a clock stepped back or a file set
// ahead, reads as now.
func TestLastFuture(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if err := Touch(dir, "s1", now.Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	if got, ok := Last(dir, "s1", now); !ok || !got.Equal(now) {
		t.Errorf("Last of a heartbeat a day ahead = %v, %v; want %v, true", got, ok, now)
	}
}

func TestTouchRefusesSymlink(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("symbolic links need privileges on Windows")
	}
	dir := t.TempDir()
	target := filepath.Join(dir, "target")
	if err := os.WriteFile(target, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Date(2020, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := os.Chtimes(target, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(Dir(dir), 0o700); err != nil {
		t.Fatal(err)
	}
	p, _ := Path(dir, "s1")
	if err := os.Symlink(target, p); err != nil {
		t.Fatal(err)
	}
	if err := Touch(dir, "s1", time.Now()); err == nil {
		t.Error("Touch through a symbolic link: no error")
	}
	if fi, _ := os.Stat(target); !fi.ModTime().Equal(old) {
		t.Errorf("Touch changed the link's target's time to %v", fi.ModTime())
	}
	if _, ok := Last(dir, "s1", time.Now()); ok {
		t.Error("Last read a symbolic link as a heartbeat")
	}
}

// A heartbeat others may write is not read or touched.
func TestHeartbeatOthersMayWrite(t *testing.T) {
	t.Parallel()
	if runtime.GOOS == "windows" {
		t.Skip("no Unix modes on Windows")
	}
	dir := t.TempDir()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if err := Touch(dir, "s1", now); err != nil {
		t.Fatal(err)
	}
	p, _ := Path(dir, "s1")
	if err := os.Chmod(p, 0o622); err != nil { //nolint:gosec // the mode aries must refuse
		t.Fatal(err)
	}
	if _, ok := Last(dir, "s1", now); ok {
		t.Error("Last read a heartbeat others may write")
	}
	if err := Touch(dir, "s1", now.Add(time.Minute)); err == nil {
		t.Error("Touch of a heartbeat others may write: no error")
	}
}

func TestPrune(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	now := time.Date(2026, 12, 14, 10, 0, 0, 0, time.UTC)
	if err := Touch(dir, "old", now.Add(-Age-time.Hour)); err != nil {
		t.Fatal(err)
	}
	if err := Touch(dir, "new", now); err != nil {
		t.Fatal(err)
	}
	Prune(dir, now.Add(-Age))
	if _, ok := Last(dir, "old", now); ok {
		t.Error("Prune kept a heartbeat older than Age")
	}
	if _, ok := Last(dir, "new", now); !ok {
		t.Error("Prune removed a fresh heartbeat")
	}
	Prune(t.TempDir(), now) // no directory: nothing to do, no panic
}
