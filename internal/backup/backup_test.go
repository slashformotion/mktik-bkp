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

	res, err := Save(dir, "home", []byte(sample), 3, false)
	if err != nil {
		t.Fatalf("Save: %v", err)
	}
	if res.Path == "" || !strings.HasSuffix(res.Path, ".rsc") {
		t.Errorf("unexpected path %q", res.Path)
	}
	if !strings.Contains(filepath.Base(res.Path), "home_") {
		t.Errorf("path %q must be prefixed with the router name", res.Path)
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

func TestParseGeneration(t *testing.T) {
	cases := map[string][3]any{
		// Unprefixed (files saved before the name prefix existed).
		"2026-01-02T150405.rsc":    {"2026-01-02T150405", 0, true},
		"2026-01-02T150405.1.rsc":  {"2026-01-02T150405", 1, true},
		"2026-01-02T150405.42.rsc": {"2026-01-02T150405", 42, true},
		// Router-name prefixed.
		"home_2026-01-02T150405.rsc":       {"2026-01-02T150405", 0, true},
		"cabin-hex_2026-01-02T150405.rsc":  {"2026-01-02T150405", 0, true},
		"rbx.500i_2026-01-02T150405.2.rsc": {"2026-01-02T150405", 2, true},
		// Millisecond precision.
		"2026-01-02T150405.500.rsc":        {"2026-01-02T150405.500", 0, true},
		"home_2026-01-02T150405.500.rsc":   {"2026-01-02T150405.500", 0, true},
		"home_2026-01-02T150405.500.2.rsc": {"2026-01-02T150405.500", 2, true},
		// One- and two-digit dot suffixes are old collision indexes,
		// not milliseconds (covered by the unprefixed cases above).
		// Not generations: rotation must ignore these even though
		// some of them end in .rsc.
		"import-2025.rsc":            {"", 0, false},
		".tmp-2026-01-02T150405.rsc": {"", 0, false},
		"notes.rsc":                  {"", 0, false},
		"2026-1-2T030405.rsc":        {"", 0, false}, // not zero-padded
		"2026-01-02T150405.X.rsc":    {"", 0, false}, // non-numeric index
		"2026-01-02T150405.rsc.bak":  {"", 0, false},
	}
	for name, want := range cases {
		ts, idx, ok := parseGeneration(name)
		if ok != want[2].(bool) || (ok && (ts != want[0].(string) || idx != want[1].(int))) {
			t.Errorf("parseGeneration(%q) = (%q, %d, %v), want %v", name, ts, idx, ok, want)
		}
	}
}

// Prefixed and unprefixed generations must rank together by timestamp,
// so directories that predate the prefix rotate correctly.
func TestRotationRanksPrefixedFiles(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"home_2026-01-03T000000.rsc", // newest
		"2026-01-02T000000.rsc",      // old, unprefixed
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(sample), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pruned, kept, err := rotate(dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 1 || kept != 1 {
		t.Fatalf("pruned=%d kept=%d, want 1/1", pruned, kept)
	}
	if _, err := os.Stat(filepath.Join(dir, "home_2026-01-03T000000.rsc")); err != nil {
		t.Errorf("newest (prefixed) file was pruned: %v", err)
	}
}

// Milliseconds must rank before the whole-second boundary of the next
// second, and within a second by milliseconds.
func TestRotationRanksMilliseconds(t *testing.T) {
	dir := t.TempDir()
	files := []string{
		"home_2026-01-02T150405.900.rsc", // newest
		"home_2026-01-02T150405.100.rsc",
		"home_2026-01-02T150404.999.rsc", // previous second
	}
	for _, f := range files {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(sample), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	pruned, kept, err := rotate(dir, 1)
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 2 || kept != 1 {
		t.Fatalf("pruned=%d kept=%d, want 2/1", pruned, kept)
	}
	if _, err := os.Stat(filepath.Join(dir, "home_2026-01-02T150405.900.rsc")); err != nil {
		t.Errorf("newest (millisecond) file was pruned: %v", err)
	}
}

// A foreign .rsc file must neither consume a keep slot nor be pruned,
// and must not displace a real generation.
func TestRotationIgnoresForeignFiles(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"2026-01-01T000000.rsc", "2026-01-02T000000.rsc", "2026-01-03T000000.rsc"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(sample), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	foreign := filepath.Join(dir, "import-2025.rsc")
	if err := os.WriteFile(foreign, []byte(sample), 0o600); err != nil {
		t.Fatal(err)
	}

	pruned, kept, err := rotate(dir, 3)
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 0 || kept != 3 {
		t.Fatalf("pruned=%d kept=%d, want 0/3 (foreign file must not count)", pruned, kept)
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Errorf("foreign file must never be removed: %v", err)
	}
}

func TestKeepTooSmall(t *testing.T) {
	if _, err := Save(t.TempDir(), "home", []byte(sample), 0, false); err == nil {
		t.Error("expected error for keep=0")
	}
}

func TestDryRunWritesNothing(t *testing.T) {
	dir := t.TempDir()
	res, err := Save(dir, "home", []byte(sample), 3, true)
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

// A temp file left behind by a crashed run must neither count as a
// generation nor be treated as a valid backup.
func TestStaleTempFileIsIgnoredByRotation(t *testing.T) {
	dir := t.TempDir()
	for _, f := range []string{"2026-01-01T000000.rsc", "2026-01-02T000000.rsc"} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte(sample), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	stale := filepath.Join(dir, ".tmp-2026-01-02T150405.1.rsc.tmp")
	if err := os.WriteFile(stale, []byte("half-written"), 0o600); err != nil {
		t.Fatal(err)
	}

	pruned, kept, err := rotate(dir, 2)
	if err != nil {
		t.Fatal(err)
	}
	if pruned != 0 || kept != 2 {
		t.Fatalf("pruned=%d kept=%d, want 0/2 (stale temp must not count)", pruned, kept)
	}
	if _, err := os.Stat(stale); err != nil {
		t.Errorf("stale temp file must not be touched by rotation: %v", err)
	}
}

// Cleanup errors on the failure paths must be surfaced, not dropped.
func TestRemoveTempFile(t *testing.T) {
	dir := t.TempDir()
	tmp := filepath.Join(dir, ".tmp-x.tmp")

	f, err := os.Create(tmp)
	if err != nil {
		t.Fatal(err)
	}
	if err := removeTempFile(f, tmp); err != nil {
		t.Fatalf("cleanup of a healthy temp file: %v", err)
	}
	if _, err := os.Stat(tmp); !os.IsNotExist(err) {
		t.Errorf("temp file still present: %v", err)
	}

	// A failed removal is reported, never swallowed.
	if err := removeTempFile(f, tmp); err == nil {
		t.Error("removing an already-removed file must return an error")
	}
}

// Save's own temp file is renamed away, so a successful Save must
// leave exactly one .rsc file and nothing else.
func TestSaveLeavesNoTempFileBehind(t *testing.T) {
	dir := t.TempDir()
	res, err := Save(dir, "home", []byte(sample), 2, false)
	if err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(entries) != 1 {
		for _, e := range entries {
			t.Logf("unexpected entry: %s", e.Name())
		}
		t.Fatalf("Save left %d entries, want exactly 1", len(entries))
	}
	if entries[0].Name() != filepath.Base(res.Path) {
		t.Errorf("entry %q is not the saved backup %q", entries[0].Name(), res.Path)
	}
}
