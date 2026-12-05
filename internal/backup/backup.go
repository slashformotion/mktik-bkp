// Package backup writes exported configurations to disk and rotates
// old generations.
package backup

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"time"
)

// Result describes one successful save.
type Result struct {
	Path   string
	Bytes  int
	Kept   int  // files kept after rotation (including the new one)
	Pruned int  // files removed by rotation
	DryRun bool // nothing was written
}

const suffix = ".rsc"

// Save writes content into dir as a timestamped .rsc file named
// "<routerName>_<timestamp>.rsc", then keeps only the newest keep
// files of that directory. The write is atomic: a temp file is
// written, fsynced and renamed into place so rotation can never see a
// partial file.
//
// routerName becomes part of the filename, so the config validates
// that it is filename-safe (letters, digits, '.', '_', '-').
func Save(dir, routerName string, content []byte, keep int, dryRun bool) (*Result, error) {
	if keep < 1 {
		return nil, fmt.Errorf("keep must be >= 1, got %d", keep)
	}
	prefix := routerName + "_"
	res := &Result{Bytes: len(content), Kept: keep, DryRun: dryRun}

	if dryRun {
		res.Path = filepath.Join(dir, prefix+time.Now().Format("2006-01-02T150405.000")+suffix)
		return res, nil
	}

	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("creating %s: %w", dir, err)
	}

	path := uniquePath(dir, prefix)
	// The temp file must never look like a backup generation: a
	// leftover from a crashed run would otherwise count towards the
	// keep limit or even be served as a backup.
	tmp := filepath.Join(dir, ".tmp-"+filepath.Base(path)+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fmt.Errorf("creating temp file: %w", err)
	}
	if _, err := f.Write(content); err != nil {
		return nil, errors.Join(
			fmt.Errorf("writing %s: %w", tmp, err),
			removeTempFile(f, tmp))
	}
	if err := f.Sync(); err != nil {
		return nil, errors.Join(
			fmt.Errorf("syncing %s: %w", tmp, err),
			removeTempFile(f, tmp))
	}
	if err := f.Close(); err != nil {
		return nil, errors.Join(
			fmt.Errorf("closing %s: %w", tmp, err), os.Remove(tmp))
	}
	if err := os.Rename(tmp, path); err != nil {
		return nil, errors.Join(
			fmt.Errorf("renaming %s to %s: %w", tmp, path, err),
			os.Remove(tmp))
	}

	res.Path = path
	pruned, kept, err := rotate(dir, keep)
	if err != nil {
		// The save itself succeeded; rotation is best-effort.
		return res, fmt.Errorf("rotating %s: %w", dir, err)
	}
	res.Pruned = pruned
	res.Kept = kept
	return res, nil
}

// removeTempFile closes f and removes tmp. Both are cleanup whose
// errors are secondary to whatever failure the caller reports, so the
// caller joins the result into its returned error instead of the
// errors being silently lost.
func removeTempFile(f *os.File, tmp string) error {
	return errors.Join(f.Close(), os.Remove(tmp))
}

// uniquePath returns a timestamp-based path that does not collide with
// an existing file (append .N when two exports land in the same
// millisecond).
func uniquePath(dir, prefix string) string {
	base := prefix + time.Now().Format("2006-01-02T150405.000")
	for i := 0; ; i++ {
		name := base
		if i > 0 {
			name = fmt.Sprintf("%s.%d", base, i)
		}
		path := filepath.Join(dir, name+suffix)
		if _, err := os.Lstat(path); errors.Is(err, os.ErrNotExist) {
			return path
		}
	}
}

// rotate removes all but the newest keep .rsc files in dir.
func rotate(dir string, keep int) (pruned, kept int, err error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, 0, fmt.Errorf("listing %s: %w", dir, err)
	}

	type gen struct {
		name string
		ts   string
		idx  int
	}
	var files []gen
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		name := e.Name()
		// Only rank files that are actual backup generations. Anything
		// else ending in .rsc (foreign files, leftovers) must neither
		// consume a keep slot nor be pruned.
		ts, idx, ok := parseGeneration(name)
		if !ok {
			continue
		}
		files = append(files, gen{name, ts, idx})
	}
	if len(files) <= keep {
		return 0, len(files), nil
	}
	// Newest first: compare the timestamp, then the collision index.
	// Lexical order alone would rank "...T150405.1" before
	// "...T150405", wrongly treating a newer file as older.
	sort.Slice(files, func(a, b int) bool {
		x, y := files[a], files[b]
		if x.ts != y.ts {
			return x.ts > y.ts
		}
		return x.idx > y.idx
	})

	for _, f := range files[keep:] {
		if err := os.Remove(filepath.Join(dir, f.name)); err != nil {
			slog.Warn("failed to remove old backup", "file", f.name, "err", err)
			continue
		}
		pruned++
	}
	return pruned, len(files) - pruned, nil
}

// genRe matches exactly the names Save produces, optionally prefixed
// with "<routerName>_":
// "2006-01-02T150405.rsc" or "home_2006-01-02T150405.500.42.rsc".
// The prefix charset mirrors config.Router's name validation. The
// millisecond part is optional so files saved before the prefix and
// millisecond precision existed keep rotating. Same-millisecond
// collisions still get the ".N" index suffix.
var genRe = regexp.MustCompile(`^(?:[A-Za-z0-9._-]+_)?(\d{4}-\d{2}-\d{2}T\d{6}(?:\.\d{3})?)(?:\.(\d+))?\.rsc$`)

// parseGeneration splits a backup filename into timestamp (including
// milliseconds when present) and same-millisecond collision index. ok
// is false for foreign files, temp files and anything else that
// rotation must ignore.
func parseGeneration(name string) (ts string, idx int, ok bool) {
	m := genRe.FindStringSubmatch(name)
	if m == nil {
		return "", 0, false
	}
	idx = 0
	if m[2] != "" {
		n, err := strconv.Atoi(m[2])
		if err != nil {
			// Index too large to be one of ours.
			return "", 0, false
		}
		idx = n
	}
	return m[1], idx, true
}
