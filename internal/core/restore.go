package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/thepixelabs/amnesiai/internal/crypto"
	"github.com/thepixelabs/amnesiai/internal/provider"
	"github.com/thepixelabs/amnesiai/internal/storage"
)

// redactedMarker is the prefix written by scan.Scan for every redacted secret.
// We look for this literal string in restored file bytes to warn the user.
const redactedMarker = "<REDACTED:"

// RestoreOptions controls the restore operation.
type RestoreOptions struct {
	BackupID     string                               // backup to restore (empty = latest)
	Providers    []string                             // subset of providers to restore (empty = all from backup)
	ProjectPaths []string                             // per-project directories forwarded to provider constructors
	Overrides    map[string]provider.ProviderOverride // per-provider allowlist tweaks
	Passphrase   string                               // decryption passphrase
	DryRun       bool                                 // if true, report what would change without writing
	OutDir       string                               // if set, extract to <OutDir>/... instead of real destinations
	Force        bool                                 // for OutDir: allow non-empty target dir
	// Files is an optional allowlist of archive paths (e.g. "claude/agents/foo.md")
	// to restore. Empty = restore every file in each selected provider. When set,
	// only entries whose ArchPath appears in this list are written. Unknown entries
	// (path not present in the backup) are silently skipped — callers should
	// pre-validate via the dry-run peek if they want strict behaviour.
	Files []string
}

// HookFile describes a hook-bearing file selected for restore so callers can
// display a diff and ask for explicit confirmation (scope policy P9).
type HookFile struct {
	Provider string
	ArchPath string
	OrigPath string
	Current  []byte // current on-disk content, or nil if the file does not exist
	Incoming []byte // content from the backup archive
}

// RestoreResult holds the outcome of a restore operation.
type RestoreResult struct {
	BackupID          string
	Providers         []string
	DryRun            bool
	OutDir            string
	Files             int        // number of files restored
	RestoredPaths     []string   // destination paths of files actually written (live restore only)
	UnencryptedBackup bool       // true if the source backup was not encrypted
	PlaceholderFiles  []string   // archive paths of files that contain <REDACTED: markers
	UnknownFiles      []string   // archive paths requested via opts.Files that were not found in the backup
	HookFiles         []HookFile // hook-bearing files included in this restore selection
}

// LoadedBackup holds an already-loaded, decrypted, and extracted backup archive.
// Callers that need to inspect/peek a backup and then restore it (CLI restore,
// TUI cherry-pick) should call LoadBackup once and pass the result to
// RestoreLoaded to avoid paying the scrypt decryption cost multiple times.
type LoadedBackup struct {
	BackupID     string
	Meta         storage.Metadata
	ArchiveFiles map[string][]byte
	Manifest     []ManifestEntry
}

// Unencrypted reports whether the backup was stored without encryption.
func (lb *LoadedBackup) Unencrypted() bool {
	return !lb.Meta.Encrypted
}

// LoadBackup resolves backupID (empty = latest), loads it from storage,
// decrypts it with passphrase, and extracts its archive once.
func LoadBackup(store storage.Storage, backupID, passphrase string) (*LoadedBackup, error) {
	if backupID == "" {
		latest, err := store.Latest()
		if err != nil {
			return nil, fmt.Errorf("find latest backup: %w", err)
		}
		backupID = latest
	}
	meta, archiveFiles, manifest, err := loadAndExtract(store, backupID, passphrase)
	if err != nil {
		return nil, err
	}
	return &LoadedBackup{
		BackupID:     backupID,
		Meta:         meta,
		ArchiveFiles: archiveFiles,
		Manifest:     manifest,
	}, nil
}

// loadAndExtract loads the backup identified by backupID, decrypts it with
// passphrase, and extracts the archive. Shared prelude for LoadBackup and Diff.
func loadAndExtract(store storage.Storage, backupID, passphrase string) (storage.Metadata, map[string][]byte, []ManifestEntry, error) {
	meta, payload, err := store.Load(backupID)
	if err != nil {
		return storage.Metadata{}, nil, nil, fmt.Errorf("load backup %s: %w", backupID, err)
	}

	payload, err = crypto.Decrypt(passphrase, payload)
	if err != nil {
		return storage.Metadata{}, nil, nil, fmt.Errorf("decrypt backup %s: %w", backupID, err)
	}

	archiveFiles, manifest, err := ExtractArchive(payload)
	if err != nil {
		return storage.Metadata{}, nil, nil, fmt.Errorf("extract backup %s: %w", backupID, err)
	}

	return meta, archiveFiles, manifest, nil
}

// Restore loads a backup from storage, decrypts it, extracts the archive,
// and writes files back through the appropriate providers.
func Restore(store storage.Storage, opts RestoreOptions) (*RestoreResult, error) {
	loaded, err := LoadBackup(store, opts.BackupID, opts.Passphrase)
	if err != nil {
		return nil, err
	}
	return RestoreLoaded(loaded, opts)
}

// RestoreLoaded executes a restore (dry-run, out-dir, or live) against an
// already-decrypted LoadedBackup without decrypting a second time.
func RestoreLoaded(loaded *LoadedBackup, opts RestoreOptions) (*RestoreResult, error) {
	if loaded == nil {
		return nil, errors.New("restore: nil LoadedBackup")
	}
	backupID := loaded.BackupID
	meta := loaded.Meta
	archiveFiles := loaded.ArchiveFiles
	manifest := loaded.Manifest

	restoreProviders := opts.Providers
	if len(restoreProviders) == 0 {
		restoreProviders = meta.Providers
	}

	// Build an O(1) lookup set for the file allowlist when one is provided.
	// matchedFiles tracks which requested paths were actually found so we can
	// surface unknowns to the caller.
	var filesAllowlist map[string]bool
	var matchedFiles map[string]bool
	if len(opts.Files) > 0 {
		filesAllowlist = make(map[string]bool, len(opts.Files))
		matchedFiles = make(map[string]bool, len(opts.Files))
		for _, f := range opts.Files {
			filesAllowlist[f] = true
		}
	}

	providerSnapshots := make(map[string]map[string][]byte)
	var selectedEntries []ManifestEntry
	for _, entry := range manifest {
		if !containsString(restoreProviders, entry.Provider) {
			continue
		}
		if filesAllowlist != nil {
			if !filesAllowlist[entry.ArchPath] {
				continue
			}
			matchedFiles[entry.ArchPath] = true
		}
		data, ok := archiveFiles[entry.ArchPath]
		if !ok {
			continue
		}
		if _, ok := providerSnapshots[entry.Provider]; !ok {
			providerSnapshots[entry.Provider] = make(map[string][]byte)
		}
		providerSnapshots[entry.Provider][entry.OrigPath] = data
		selectedEntries = append(selectedEntries, entry)
	}

	// Compute unknown paths: requested but not present in the backup after
	// provider filtering.
	var unknownFiles []string
	for _, f := range opts.Files {
		if !matchedFiles[f] {
			unknownFiles = append(unknownFiles, f)
		}
	}

	// When an explicit file list was given and zero entries matched, the caller
	// almost certainly made a mistake (e.g. wrong provider scope). Return an
	// error rather than silently "succeeding" with zero files restored.
	if len(opts.Files) > 0 && len(matchedFiles) == 0 {
		return nil, fmt.Errorf("no files matched the --files filter; requested: %v", opts.Files)
	}

	// Scan all files for <REDACTED: markers so we can warn the user post-
	// restore. Done before the dry-run branch so it applies to dry-run too.
	var placeholderFiles []string
	marker := []byte(redactedMarker)
	for archPath, data := range archiveFiles {
		if bytes.Contains(data, marker) {
			placeholderFiles = append(placeholderFiles, archPath)
		}
	}
	sort.Strings(placeholderFiles)

	// Identify hook-bearing files among the selected entries (policy P9).
	hookFiles := collectHookFiles(selectedEntries, archiveFiles, opts)

	if opts.DryRun {
		fileCount := 0
		for _, snap := range providerSnapshots {
			fileCount += len(snap)
		}
		return &RestoreResult{
			BackupID:          backupID,
			Providers:         restoreProviders,
			DryRun:            true,
			OutDir:            opts.OutDir,
			Files:             fileCount,
			UnencryptedBackup: !meta.Encrypted,
			PlaceholderFiles:  placeholderFiles,
			UnknownFiles:      unknownFiles,
			HookFiles:         hookFiles,
		}, nil
	}

	// Out-dir mode: extract only, no live destinations touched.
	if opts.OutDir != "" {
		resolvedOut, err := validateOutDir(opts.OutDir, restoreProviders, opts.ProjectPaths, opts.Force)
		if err != nil {
			return nil, err
		}
		totalFiles := 0
		for provName, snapshot := range providerSnapshots {
			p, err := provider.Get(provName, provider.ProviderOpts{
				ProjectPaths: opts.ProjectPaths,
				Overrides:    opts.Overrides,
			})
			if err != nil {
				return nil, fmt.Errorf("get provider %s for restore: %w", provName, err)
			}
			if err := p.RestoreTo(resolvedOut, snapshot); err != nil {
				return nil, fmt.Errorf("restore provider %s to %s: %w", provName, resolvedOut, err)
			}
			totalFiles += len(snapshot)
		}
		return &RestoreResult{
			BackupID:          backupID,
			Providers:         restoreProviders,
			OutDir:            resolvedOut,
			Files:             totalFiles,
			UnencryptedBackup: !meta.Encrypted,
			PlaceholderFiles:  placeholderFiles,
			UnknownFiles:      unknownFiles,
			HookFiles:         hookFiles,
		}, nil
	}

	// Live restore.
	totalFiles := 0
	var restoredProviders []string
	var restoredPaths []string
	for provName, snapshot := range providerSnapshots {
		p, err := provider.Get(provName, provider.ProviderOpts{
			ProjectPaths: opts.ProjectPaths,
			Overrides:    opts.Overrides,
		})
		if err != nil {
			return nil, fmt.Errorf("get provider %s for restore: %w", provName, err)
		}
		if err := p.RestoreTo("", snapshot); err != nil {
			return nil, fmt.Errorf("restore provider %s: %w", provName, err)
		}
		restoredProviders = append(restoredProviders, provName)
		totalFiles += len(snapshot)
		for origPath := range snapshot {
			restoredPaths = append(restoredPaths, origPath)
		}
	}
	sort.Strings(restoredProviders)
	sort.Strings(restoredPaths)

	return &RestoreResult{
		BackupID:          backupID,
		Providers:         restoredProviders,
		DryRun:            false,
		Files:             totalFiles,
		RestoredPaths:     restoredPaths,
		UnencryptedBackup: !meta.Encrypted,
		PlaceholderFiles:  placeholderFiles,
		UnknownFiles:      unknownFiles,
		HookFiles:         hookFiles,
	}, nil
}

// IsHookBearingFile reports whether an archive entry is a hook script or a
// settings file that defines executable hooks (scope policy P9).
func IsHookBearingFile(archPath string, data []byte) bool {
	slashed := filepath.ToSlash(archPath)
	parts := strings.Split(slashed, "/")
	for _, seg := range parts[:len(parts)-1] {
		if seg == "hooks" {
			return true
		}
	}
	base := strings.ToLower(filepath.Base(slashed))
	if base == "hooks.json" {
		return true
	}
	if strings.HasSuffix(base, ".json") {
		var doc map[string]json.RawMessage
		if err := json.Unmarshal(data, &doc); err == nil {
			if raw, ok := doc["hooks"]; ok {
				trimmed := bytes.TrimSpace(raw)
				if len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) && !bytes.Equal(trimmed, []byte("{}")) && !bytes.Equal(trimmed, []byte("[]")) {
					return true
				}
			}
		}
	}
	if strings.HasSuffix(base, ".toml") {
		text := string(data)
		if strings.Contains(text, "[hooks]") || strings.Contains(text, "[managed_hooks]") || strings.Contains(text, "[[hooks") {
			return true
		}
	}
	return false
}

// collectHookFiles returns HookFile entries for every hook-bearing file in
// selected whose incoming bytes differ from the current on-disk file.
func collectHookFiles(selected []ManifestEntry, archiveFiles map[string][]byte, opts RestoreOptions) []HookFile {
	// Cache current provider snapshots lazily so we only read providers that
	// actually contain a hook-bearing entry.
	currentByProvider := make(map[string]map[string][]byte)
	var hooks []HookFile
	for _, entry := range selected {
		incoming := archiveFiles[entry.ArchPath]
		if !IsHookBearingFile(entry.ArchPath, incoming) {
			continue
		}
		curSnap, loaded := currentByProvider[entry.Provider]
		if !loaded {
			if p, err := provider.Get(entry.Provider, provider.ProviderOpts{
				ProjectPaths: opts.ProjectPaths,
				Overrides:    opts.Overrides,
			}); err == nil {
				if snap, rerr := p.Read(); rerr == nil {
					curSnap = snap
				}
			}
			currentByProvider[entry.Provider] = curSnap
		}
		var cur []byte
		if curSnap != nil {
			cur = curSnap[entry.OrigPath]
		}
		if bytes.Equal(cur, incoming) {
			continue // unchanged hook file; no hook modification on disk
		}
		hooks = append(hooks, HookFile{
			Provider: entry.Provider,
			ArchPath: entry.ArchPath,
			OrigPath: entry.OrigPath,
			Current:  cur,
			Incoming: incoming,
		})
	}
	sort.Slice(hooks, func(i, j int) bool {
		return hooks[i].ArchPath < hooks[j].ArchPath
	})
	return hooks
}

// validateOutDir ensures outDir is a safe inspection target:
//   - resolves to an absolute path
//   - is not equal to or inside any provider's baseDir
//   - is not equal to or inside any configured project path
//   - is empty, OR force=true (we still never delete pre-existing files)
func validateOutDir(outDir string, providerNames []string, projectPaths []string, force bool) (string, error) {
	if outDir == "" {
		return "", errors.New("validateOutDir: empty path")
	}
	abs, err := filepath.Abs(outDir)
	if err != nil {
		return "", fmt.Errorf("resolve out-dir: %w", err)
	}
	// Resolve symlinks if the path exists; otherwise use the abs form so a
	// not-yet-created dir is still acceptable.
	if real, err := filepath.EvalSymlinks(abs); err == nil {
		abs = real
	}

	if err := refuseIfClashesProviders(abs, providerNames); err != nil {
		return "", err
	}
	for _, proj := range projectPaths {
		expanded := expandHomePath(proj)
		expandedAbs, err := filepath.Abs(expanded)
		if err != nil {
			continue
		}
		if real, err := filepath.EvalSymlinks(expandedAbs); err == nil {
			expandedAbs = real
		}
		if pathOverlaps(abs, expandedAbs) {
			return "", fmt.Errorf("--out-dir %s overlaps configured project path %s; choose a different directory", abs, expandedAbs)
		}
	}

	info, err := os.Stat(abs)
	switch {
	case os.IsNotExist(err):
		if mkErr := os.MkdirAll(abs, 0700); mkErr != nil {
			return "", fmt.Errorf("create out-dir: %w", mkErr)
		}
	case err != nil:
		return "", fmt.Errorf("stat out-dir: %w", err)
	default:
		if !info.IsDir() {
			return "", fmt.Errorf("--out-dir %s is not a directory", abs)
		}
		entries, _ := os.ReadDir(abs)
		if len(entries) > 0 && !force {
			return "", fmt.Errorf("--out-dir %s is not empty; pass --force to allow writing into it (existing files are never deleted)", abs)
		}
	}
	return abs, nil
}

// refuseIfClashesProviders returns an error if outDir equals or contains any
// provider's known base directory.
func refuseIfClashesProviders(outDir string, providerNames []string) error {
	if len(providerNames) == 0 {
		providerNames = provider.Names()
	}
	for _, name := range providerNames {
		p, err := provider.Get(name, provider.ProviderOpts{})
		if err != nil {
			continue
		}
		base := providerBaseDir(p)
		if base == "" {
			continue
		}
		baseAbs, err := filepath.Abs(base)
		if err != nil {
			continue
		}
		if real, err := filepath.EvalSymlinks(baseAbs); err == nil {
			baseAbs = real
		}
		if pathOverlaps(outDir, baseAbs) {
			return fmt.Errorf("--out-dir %s overlaps provider %s's base directory %s; choose a different directory", outDir, name, baseAbs)
		}
	}
	return nil
}

// pathOverlaps returns true when a == b, a contains b, or b contains a.
func pathOverlaps(a, b string) bool {
	ca := filepath.Clean(a)
	cb := filepath.Clean(b)
	if ca == cb {
		return true
	}
	sep := string(filepath.Separator)
	return strings.HasPrefix(ca+sep, cb+sep) || strings.HasPrefix(cb+sep, ca+sep)
}

// providerBaseDir extracts a provider's base directory using a duck-typed
// interface. Providers expose their base via baseDir()/base()/Base() in
// various concrete types; rather than refactor every provider to surface this
// uniformly, we use reflection-free type assertions on a tiny interface.
func providerBaseDir(p provider.Provider) string {
	type baseDirReporter interface{ BaseDir() string }
	if b, ok := p.(baseDirReporter); ok {
		return b.BaseDir()
	}
	return ""
}

// expandHomePath expands a leading "~/" into the user's home directory.
func expandHomePath(p string) string {
	if !strings.HasPrefix(p, "~/") {
		return p
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return p
	}
	return filepath.Join(home, p[2:])
}

// PeekArchive loads a backup and returns its manifest entries (archive path,
// provider, orig path) without writing any files. Used by the TUI to populate
// the cherry-pick file picker. Decryption errors surface to the caller.
// The second return value is true when the backup was stored unencrypted.
func PeekArchive(store storage.Storage, backupID, passphrase string) ([]ManifestEntry, bool, error) {
	loaded, err := LoadBackup(store, backupID, passphrase)
	if err != nil {
		return nil, false, err
	}
	return loaded.Manifest, loaded.Unencrypted(), nil
}

func containsString(slice []string, s string) bool {
	for _, v := range slice {
		if v == s {
			return true
		}
	}
	return false
}
