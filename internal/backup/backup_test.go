package backup

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const sample = "# dec/05/2026 03:15:00 by RouterOS 7.14.3\n/export header\n"

func TestSaveAndRotate(t *testing.T) {
	dir := t.TempDir()

	// Seed 3 old generations.
	old1 := filepath.Join(dir, "2026-01-01T000000.rsc")
	old2 := filepath.Join(dir, "2026-01-02T000000.rsc")
	old3 := filepath.Join(dir, "2026-01-03T000000.rsc")
	for _, f := range []string{old1, old2, old3} {
		if err := os.WriteFile(f, []byte(sample), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// A non-.rsc file must never be touched by rotation.
	stray := filepath.Join(dir, "notes.txt")
	if err := os.WriteFile(stray, []byte("keep me"), 0o600); err != nil {
		t.Fatal(err)
	}

	res, err := Save(dir, []byte(sample), 3, false)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if res.Path == "" || !strings.HasSuffix(res.Path, ".rsc") {
		t.Errorf("unexpected path %q", res.Path)
	}
	if res.Bytes != len(sample) {
		t.Errorf("Bytes = %d, want %d", res.Bytes, len(sample))
	}
	if res.Pruned != 1 {
		t.Errorf("Pruned = %d, want 1 (oldest removed)", res.Pruned)
	}
	if res.Kept != 3 {
		t.Errorf("Kept = %d, want 3", res.Kept)
	}

	// The new file must exist, the oldest of the seeds must be gone.
	if _, err := os.Stat(res.Path); err != nil {
		t.Fatalf("new backup missing: %v", err)
	}
	if _, err := os.Stat(old1); !os.IsNotExist(err) {
		t.Errorf("oldest backup still present")
	}
	for _, f := range []string{old2, old3, stray} {
		if _, err := os.Stat(f); err != nil {
			t.Errorf("%s should still exist: %v", f, err)
		}
	}

	// Content round-trips.
	b, err := os.ReadFile(res.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != sample {
		t.Errorf("content mismatch: %q", b)
	}
}

func TestSameSecondCollisionSortsCorrectly(t *testing.T) {
	// Filenames: the bare timestamp is older than its ".N" collision
	// sibling. A lexical sort would prune the newest file.
	dir := t.TempDir()
	base := "2026-01-02T150405"
	files := []string{
		base + ".rsc",   // previous run, oldest
		base + ".1.rsc", // this run, newest
		"2026-01-02T150406.rsc",
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(sample), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pruned, kept, err := rotate(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 1 || kept != 2 {
		t.Fatalf("pruned=%d kept=%d, want 1/2", pruned, kept)
	}
	if _, err := os.Stat(filepath.Join(dir, base+".1.rsc")); err != nil {
		t.Errorf("the newest file was pruned instead of the oldest")
	}
}

func TestSplitGen(t *testing.T) {
	cases := map[string][2]any{
		"2026-01-02T150405.rsc":    {"2026-01-02T150405", 0},
		"2026-01-02T150405.1.rsc":  {"2026-01-02T150405", 1},
		"2026-01-02T150405.42.rsc": {"2026-01-02T150405", 42},
	}
	for name, want := range cases {
		ts, idx := splitGen(name)
		if ts != want[0].(string) || idx != want[1].(int) {
			t.Errorf("splitGen(%q) = (%q, %d), want (%q, %d)", name, ts, idx, want[0], want[1])
		}
	}
}

func TestKeepTooSmall(t *testing.T) {
	if _, err := Save(t.TempDir(), []byte(sample), 0, false); err == nil {
		t.Error("expected error for keep=0")
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	dir := t.TempDir()
	res, err := Save(dir, []byte(sample), 3, true)
	if err != nil {
		t.Fatal(err)
	}
	if !res.DryRun {
		t.Error("DryRun flag not set")
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 0 {
		t.Errorf("dry run wrote %d entries, want 0", len(entries))
	}
}
