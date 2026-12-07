// Package fsutil provides shared filesystem, allowlist, symlink, credential-
// filtering, and atomic-write helpers used by all amnesiai providers.
package fsutil

import (
	"bytes"
	"fmt"
	"io/fs"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/thepixelabs/amnesiai/internal/provider"
)

// ApplyOverride returns a copy of base extended by ExtraFiles and shrunk by
// ExcludeFiles. Both lists are case-sensitive basenames.
func ApplyOverride(base map[string]bool, ov provider.ProviderOverride) map[string]bool {
	out := make(map[string]bool, len(base)+len(ov.ExtraFiles))
	for k, v := range base {
		out[k] = v
	}
	for _, f := range ov.ExtraFiles {
		if f != "" {
			out[f] = true
		}
	}
	for _, f := range ov.ExcludeFiles {
		delete(out, f)
	}
	return out
}

// IsMarkdown reports whether a path's basename ends with ".md" (case-insensitive).
func IsMarkdown(rel string) bool {
	return strings.HasSuffix(strings.ToLower(filepath.Base(rel)), ".md")
}

// IsJunkDir reports whether a directory basename should never be descended into
// (dot-directories like .git/.trash/.system, Python bytecode caches, or
// node_modules).
func IsJunkDir(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	switch name {
	case "__pycache__", "node_modules":
		return true
	}
	return false
}

// IsJunkFile reports whether a file basename is an ephemeral cache, bytecode,
// SQLite/DB state, or editor backup file that should never be backed up.
func IsJunkFile(name string) bool {
	if strings.HasPrefix(name, ".") {
		return true
	}
	lower := strings.ToLower(name)
	for _, suffix := range []string{
		".pyc", ".pyo",
		".sqlite", ".sqlite-shm", ".sqlite-wal",
		".db", ".db-shm", ".db-wal",
		".bak", ".tmp", ".swp",
	} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	if strings.Contains(lower, ".sqlite-") || strings.Contains(lower, ".bak-") || strings.Contains(lower, ".bak2-") || strings.Contains(lower, ".yours-backup") {
		return true
	}
	return false
}

// HasHiddenOrJunkSegment reports whether any directory segment in rel is a
// hidden or junk directory (e.g. ".trash/foo/SKILL.md" or "hooks/__pycache__/x.pyc").
func HasHiddenOrJunkSegment(rel string) bool {
	slashed := filepath.ToSlash(rel)
	parts := strings.Split(slashed, "/")
	if len(parts) <= 1 {
		return false
	}
	for _, seg := range parts[:len(parts)-1] {
		if seg == "" || seg == "." {
			continue
		}
		if IsJunkDir(seg) {
			return true
		}
	}
	return false
}

// NotHidden returns true when rel has no hidden/junk directory segments and its
// basename is not a hidden or junk file.
func NotHidden(rel string) bool {
	if HasHiddenOrJunkSegment(rel) {
		return false
	}
	return !IsJunkFile(filepath.Base(rel))
}

// IsCredentialFilename reports whether a file basename looks like credential or
// key material (scope policy P3). Markdown documentation files (e.g.
// author-voice.md, tokens-and-sessions.md, credentials.md) are exempted from
// substring matching because they are prose and are still scanned by gitleaks.
func IsCredentialFilename(name string) bool {
	lower := strings.ToLower(name)
	for _, ext := range []string{".key", ".pem", ".p12", ".pfx"} {
		if strings.HasSuffix(lower, ext) {
			return true
		}
	}
	// Never exempt markdown prose from key-extension checks above, but do not
	// false-positive on docs like "author-voice.md" or "credentials.md".
	if strings.HasSuffix(lower, ".md") {
		return false
	}
	if strings.HasPrefix(lower, "auth") && !strings.HasPrefix(lower, "author") {
		return true
	}
	for _, term := range []string{"oauth", "creds", "credential", "token", "secret", "api_key", "apikey", "private_key"} {
		if strings.Contains(lower, term) {
			return true
		}
	}
	return false
}

// WalkSubdir walks root recursively and returns absolute paths of regular files
// (or symlinks-to-files) matching pred(relFromBase).
//
// Invariants enforced automatically:
//   - Symlinks-to-files are followed; symlinks-to-directories are skipped (P6).
//   - Hidden/junk directories (.git, .trash, __pycache__, node_modules) are skipped.
//   - Credential filenames (P3) and junk files (*.pyc, *.sqlite*, *.db*, .DS_Store) are skipped.
//   - Optional skipDir(relFromBase) skips provider-specific subdirectories (e.g. skills/synced).
func WalkSubdir(root, baseDir, providerTag string, pred func(rel string) bool, skipDir func(rel string) bool) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			log.Printf("%s: walk %s: %v", providerTag, path, walkErr)
			return nil
		}

		linfo, lstatErr := os.Lstat(path)
		if lstatErr != nil {
			return nil
		}
		if linfo.Mode()&os.ModeSymlink != 0 {
			tinfo, terr := os.Stat(path)
			if terr != nil {
				log.Printf("%s: skip broken symlink %s: %v", providerTag, path, terr)
				return nil
			}
			if tinfo.IsDir() {
				return filepath.SkipDir
			}
		}

		if path == root {
			return nil
		}

		rel, relErr := filepath.Rel(baseDir, path)
		if relErr != nil {
			return nil
		}

		if d.IsDir() {
			if IsJunkDir(d.Name()) || (skipDir != nil && skipDir(rel)) {
				return filepath.SkipDir
			}
			return nil
		}

		if IsJunkFile(d.Name()) || IsCredentialFilename(d.Name()) {
			return nil
		}
		if pred != nil && !pred(rel) {
			return nil
		}
		out = append(out, path)
		return nil
	})
	return out, err
}

// DiffSnapshots compares current on-disk contents against a stored snapshot.
func DiffSnapshots(current, snapshot map[string][]byte) []provider.DiffEntry {
	seen := make(map[string]bool, len(current)+len(snapshot))
	for k := range current {
		seen[k] = true
	}
	for k := range snapshot {
		seen[k] = true
	}

	entries := make([]provider.DiffEntry, 0, len(seen))
	for rel := range seen {
		cur, inCurrent := current[rel]
		snap, inSnapshot := snapshot[rel]

		var status string
		switch {
		case inCurrent && !inSnapshot:
			status = "added"
		case !inCurrent && inSnapshot:
			status = "deleted"
		case bytes.Equal(cur, snap):
			status = "unchanged"
		default:
			status = "modified"
		}

		entries = append(entries, provider.DiffEntry{
			Path:   rel,
			Status: status,
			Before: snap,
			After:  cur,
		})
	}
	return entries
}

// RerootPath returns dest unchanged when root is empty. Otherwise it joins dest
// under root, stripping the leading separator for absolute destinations so the
// real layout is mirrored inside root.
func RerootPath(root, dest string) string {
	if root == "" {
		return dest
	}
	clean := filepath.Clean(dest)
	if filepath.IsAbs(clean) {
		return filepath.Join(root, clean[1:])
	}
	return filepath.Join(root, clean)
}

// IsUnder reports whether path is inside (or equal to) dir.
func IsUnder(path, dir string) bool {
	clean := filepath.Clean(path)
	cleanDir := filepath.Clean(dir)
	return clean == cleanDir ||
		strings.HasPrefix(clean, cleanDir+string(filepath.Separator))
}

// IsUnderAny reports whether dest is inside any of the given project paths
// (expanding leading "~/" on each entry).
func IsUnderAny(dest string, projectPaths []string) bool {
	for _, proj := range projectPaths {
		if IsUnder(dest, ExpandHome(proj)) {
			return true
		}
	}
	return false
}

// ExpandHome replaces a leading "~/" with the user's home directory.
func ExpandHome(path string) string {
	if !strings.HasPrefix(path, "~/") {
		return path
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return path
	}
	return filepath.Join(home, path[2:])
}

// FileOrSymlinkToFileExists returns true if path exists and, after following
// symlinks, refers to a regular file.
func FileOrSymlinkToFileExists(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}
	return info.Mode().IsRegular()
}

// DirExists returns true if path exists and is a directory (not a symlink-to-dir).
func DirExists(path string) bool {
	info, err := os.Lstat(path)
	if err != nil {
		return false
	}
	return info.IsDir()
}

// AtomicWrite creates parent directories then writes data to dest atomically.
// If dest is a symlink, it resolves to the underlying target so dotfile
// symlinks are preserved rather than replaced with regular files (P6).
func AtomicWrite(dest string, data []byte) error {
	if info, err := os.Lstat(dest); err == nil && info.Mode()&os.ModeSymlink != 0 {
		if resolved, evErr := filepath.EvalSymlinks(dest); evErr == nil {
			dest = resolved
		}
	}

	dir := filepath.Dir(dest)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return fmt.Errorf("mkdir %s: %w", dir, err)
	}

	tmp := dest + ".amnesiai.tmp"
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return fmt.Errorf("write tmp %s: %w", tmp, err)
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("rename %s -> %s: %w", tmp, dest, err)
	}
	return nil
}
