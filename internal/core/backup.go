// Package core orchestrates backup, restore, and diff operations across
// all providers, storage backends, encryption, and secret scanning.
package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/thepixelabs/amnesiai/internal/crypto"
	"github.com/thepixelabs/amnesiai/internal/provider"
	"github.com/thepixelabs/amnesiai/internal/scan"
	"github.com/thepixelabs/amnesiai/internal/storage"
)

// BackupOptions controls the backup operation.
type BackupOptions struct {
	Providers      []string                             // provider names to back up
	ProjectPaths   []string                             // per-project directories forwarded to provider constructors
	Overrides      map[string]provider.ProviderOverride // per-provider allowlist tweaks
	Passphrase     string                               // encryption passphrase (empty = no encryption)
	Labels         map[string]string                    // user-defined labels
	Message        string                               // optional commit message override
	NoEncrypt      bool                                 // true when caller explicitly opted out of encryption
	ForceNoEncrypt bool                                 // suppresses the secrets-found guard when NoEncrypt is true
	DryRun         bool                                 // discover and scan only; do not archive, encrypt, or write to storage
}

// BackupResult holds the outcome of a backup operation.
type BackupResult struct {
	ID        string
	Timestamp time.Time
	Providers []string
	Findings  map[string][]scan.Finding // per-provider secret findings
	Files     map[string][]string       // per-provider list of paths included in the archive
	DryRun    bool                      // true when BackupOptions.DryRun was set
}

// fileEntry holds a single file's provider, relative path, and content for
// archiving.
type fileEntry struct {
	providerName string
	path         string
	data         []byte
}

// Backup performs a full backup: discover files from each provider, scan for
// secrets, archive into a tar.gz, optionally encrypt, and save to storage.
func Backup(store storage.Storage, opts BackupOptions) (*BackupResult, error) {
	providers, err := provider.GetMultiple(opts.Providers, provider.ProviderOpts{
		ProjectPaths: opts.ProjectPaths,
		Overrides:    opts.Overrides,
	})
	if err != nil {
		return nil, fmt.Errorf("get providers: %w", err)
	}

	// findingSource carries original data alongside scan results so we can hash
	// raw secret bytes when building storage.FindingSummary entries.
	type findingSource struct {
		relPath  string
		origData []byte
		findings []scan.Finding
	}

	allFindings := make(map[string][]scan.Finding)
	allFindingData := make(map[string][]findingSource)

	// Collect and scan data from all providers.
	// Track the names of providers that were actually resolved (may differ from
	// opts.Providers when opts.Providers is empty and all registered providers
	// are used).
	var files []fileEntry
	actualProviderNames := make([]string, 0, len(providers))
	perProviderFiles := make(map[string][]string, len(providers))

	for _, p := range providers {
		actualProviderNames = append(actualProviderNames, p.Name())
		snapshot, err := p.Read()
		if err != nil {
			return nil, fmt.Errorf("read provider %s: %w", p.Name(), err)
		}
		perProviderFiles[p.Name()] = make([]string, 0, len(snapshot))

		for path, data := range snapshot {
			perProviderFiles[p.Name()] = append(perProviderFiles[p.Name()], path)
			var archiveData []byte
			var findings []scan.Finding

			if opts.Passphrase != "" {
				// Encryption is on: keep raw bytes, only report findings.
				var scanErr error
				findings, scanErr = scan.ScanReport(path, data)
				if scanErr != nil {
					// Fail closed: a scan init failure is a hard error when encryption
					// is on. We cannot guarantee the archive is safe to produce.
					return nil, fmt.Errorf("secret scan failed for %s/%s (backup aborted): %w",
						p.Name(), path, scanErr)
				}
				archiveData = data
			} else {
				// No encryption: redact secrets so they are not stored in plaintext.
				var redacted []byte
				var scanErr error
				redacted, findings, scanErr = scan.Scan(path, data)
				if scanErr != nil {
					// Fail closed: cannot guarantee secrets are redacted.
					return nil, fmt.Errorf("secret scan failed for %s/%s (backup aborted): %w",
						p.Name(), path, scanErr)
				}
				archiveData = redacted
			}

			if len(findings) > 0 {
				allFindings[p.Name()] = append(allFindings[p.Name()], findings...)
				allFindingData[p.Name()] = append(allFindingData[p.Name()], findingSource{
					relPath:  path,
					origData: data, // original, pre-redaction bytes for hashing
					findings: findings,
				})
			}

			files = append(files, fileEntry{
				providerName: p.Name(),
				path:         path,
				data:         archiveData,
			})
		}
	}

	// Security guard S2: when the caller opted out of encryption, refuse to
	// proceed if secrets were found unless --force-no-encrypt is also set.
	if opts.NoEncrypt && !opts.ForceNoEncrypt {
		totalSecrets := 0
		for _, fs := range allFindings {
			totalSecrets += len(fs)
		}
		if totalSecrets > 0 {
			return nil, fmt.Errorf(
				"%d secret(s) detected in provider files; refusing to create an unencrypted archive "+
					"(use --force-no-encrypt to override, or remove --no-encrypt to encrypt)",
				totalSecrets,
			)
		}
	}

	if opts.DryRun {
		for _, paths := range perProviderFiles {
			sort.Strings(paths)
		}
		return &BackupResult{
			Timestamp: time.Now().UTC(),
			Providers: actualProviderNames,
			Findings:  allFindings,
			Files:     perProviderFiles,
			DryRun:    true,
		}, nil
	}

	// Build storage findings: RuleID, sanitized relative path, and hex SHA-256
	// of the raw secret bytes. The secret itself is never stored, and absolute
	// per-project paths are stripped to avoid leaking local directory names in
	// unencrypted metadata.json.
	var storedFindings map[string][]storage.FindingSummary
	if len(allFindingData) > 0 {
		storedFindings = make(map[string][]storage.FindingSummary)
		for provName, sources := range allFindingData {
			for _, src := range sources {
				sanitizedPath := sanitizeMetadataPath(src.relPath, opts.ProjectPaths)
				for _, f := range src.findings {
					var secretHash string
					if f.StartByte >= 0 && f.EndByte <= len(src.origData) && f.StartByte < f.EndByte {
						raw := src.origData[f.StartByte:f.EndByte]
						sum := sha256.Sum256(raw)
						secretHash = hex.EncodeToString(sum[:])
					}
					storedFindings[provName] = append(storedFindings[provName], storage.FindingSummary{
						RuleID:     f.Type,
						File:       sanitizedPath,
						SecretHash: secretHash,
					})
				}
			}
		}
	}

	// Create tar.gz archive.
	payload, err := createArchive(files)
	if err != nil {
		return nil, fmt.Errorf("create archive: %w", err)
	}

	// Encrypt if passphrase is provided.
	payload, err = crypto.Encrypt(opts.Passphrase, payload)
	if err != nil {
		return nil, fmt.Errorf("encrypt: %w", err)
	}

	// Clone user labels and attach internal _filecount_<provider> entries so
	// git commit messages can report per-provider file count deltas.
	metaLabels := make(map[string]string, len(opts.Labels)+len(perProviderFiles))
	for k, v := range opts.Labels {
		metaLabels[k] = v
	}
	for provName, paths := range perProviderFiles {
		metaLabels["_filecount_"+provName] = strconv.Itoa(len(paths))
	}

	// Build metadata using the names of providers that were actually resolved,
	// not opts.Providers (which may be empty when all providers are requested).
	now := time.Now().UTC()
	meta := storage.Metadata{
		ID:        now.Format("20060102T150405Z"),
		Timestamp: now,
		Providers: actualProviderNames,
		Labels:    metaLabels,
		Message:   opts.Message,
		Encrypted: opts.Passphrase != "",
		Findings:  storedFindings,
	}

	// Save to storage.
	id, err := store.Save("backup", meta, payload)
	if err != nil {
		return nil, fmt.Errorf("save backup: %w", err)
	}

	for _, paths := range perProviderFiles {
		sort.Strings(paths)
	}

	return &BackupResult{
		ID:        id,
		Timestamp: now,
		Providers: actualProviderNames,
		Findings:  allFindings,
		Files:     perProviderFiles,
	}, nil
}

// createArchive packs file entries into a tar.gz byte slice.
// Files are stored as <providerName>/<relative-path> inside the archive.
func createArchive(files []fileEntry) ([]byte, error) {
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)

	for _, f := range files {
		// Use provider name as top-level directory, then the full relative path.
		// Using the full path (not just the basename) prevents collisions when
		// two files share a basename in different subdirectories.
		name := filepath.Join(f.providerName, filepath.ToSlash(f.path))

		header := &tar.Header{
			Name:    name,
			Size:    int64(len(f.data)),
			Mode:    0600,
			ModTime: time.Now().UTC(),
		}
		if err := tw.WriteHeader(header); err != nil {
			return nil, fmt.Errorf("write tar header for %s: %w", name, err)
		}
		if _, err := tw.Write(f.data); err != nil {
			return nil, fmt.Errorf("write tar data for %s: %w", name, err)
		}
	}

	// Write manifest with original paths.
	type manifestEntry struct {
		Provider string `json:"provider"`
		ArchPath string `json:"arch_path"`
		OrigPath string `json:"orig_path"`
	}
	var manifest []manifestEntry
	for _, f := range files {
		manifest = append(manifest, manifestEntry{
			Provider: f.providerName,
			ArchPath: filepath.Join(f.providerName, filepath.ToSlash(f.path)),
			OrigPath: f.path,
		})
	}
	manifestBytes, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("marshal manifest: %w", err)
	}
	mHeader := &tar.Header{
		Name:    "manifest.json",
		Size:    int64(len(manifestBytes)),
		Mode:    0600,
		ModTime: time.Now().UTC(),
	}
	if err := tw.WriteHeader(mHeader); err != nil {
		return nil, fmt.Errorf("write manifest header: %w", err)
	}
	if _, err := tw.Write(manifestBytes); err != nil {
		return nil, fmt.Errorf("write manifest data: %w", err)
	}

	if err := tw.Close(); err != nil {
		return nil, fmt.Errorf("close tar: %w", err)
	}
	if err := gw.Close(); err != nil {
		return nil, fmt.Errorf("close gzip: %w", err)
	}

	return buf.Bytes(), nil
}

// extractSentinel is a synthetic absolute path used only for path-traversal
// validation. It is never written to disk; it acts as the "destination root"
// against which all archive paths are checked.
const extractSentinel = "/amnesiai-extract-root"

// ExtractArchive unpacks a tar.gz archive and returns a map of archive path to content,
// plus the manifest entries for path mapping.
//
// Path-traversal safety: every entry's resolved path is checked to remain
// inside the synthetic sentinel root. Entries whose cleaned path escapes the
// root (via "..", absolute paths, or symlinks-to-outside) are rejected with an
// error. No bytes are written to disk — this function is in-memory only — but
// the validation prevents callers from being tricked into writing outside a
// destination directory when they subsequently use the returned paths.
func ExtractArchive(payload []byte) (map[string][]byte, []ManifestEntry, error) {
	gr, err := gzip.NewReader(bytes.NewReader(payload))
	if err != nil {
		return nil, nil, fmt.Errorf("open gzip: %w", err)
	}
	defer func() { _ = gr.Close() }()

	tr := tar.NewReader(gr)
	files := make(map[string][]byte)

	// safeRoot is the normalised sentinel we test every entry against.
	safeRoot := filepath.Clean(extractSentinel) + string(os.PathSeparator)

	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("read tar: %w", err)
		}

		// Reject symlinks entirely — they can point outside the destination.
		if header.Typeflag == tar.TypeSymlink || header.Typeflag == tar.TypeLink {
			return nil, nil, fmt.Errorf("illegal entry in archive: symlink/hardlink not permitted: %s", header.Name)
		}

		// Reject dangerous path forms before any further processing.
		// These checks must come before filepath.IsAbs / filepath.Join because
		// some forms (empty name, null bytes, Windows backslashes) can bypass
		// the later join-based check on some platforms.
		if header.Name == "" || strings.Contains(header.Name, "\\") || strings.ContainsRune(header.Name, 0) {
			return nil, nil, fmt.Errorf("illegal path in archive: %q", header.Name)
		}

		// Reject absolute paths before filepath.Join sees them — filepath.Join
		// drops the prefix when the second argument starts with "/", so an
		// absolute entry like "/etc/passwd" would silently pass the join check.
		if filepath.IsAbs(header.Name) {
			return nil, nil, fmt.Errorf("illegal path in archive: %s", header.Name)
		}

		// Validate that the path cannot escape the destination root.
		// filepath.Join cleans ".." sequences; we then check that the result
		// remains inside safeRoot.
		target := filepath.Join(extractSentinel, header.Name)
		if !strings.HasPrefix(filepath.Clean(target)+string(os.PathSeparator), safeRoot) {
			return nil, nil, fmt.Errorf("illegal path in archive: %s", header.Name)
		}

		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, nil, fmt.Errorf("read tar entry %s: %w", header.Name, err)
		}
		files[header.Name] = data
	}

	// Parse manifest if present.
	var manifest []ManifestEntry
	if manifestData, ok := files["manifest.json"]; ok {
		if err := json.Unmarshal(manifestData, &manifest); err != nil {
			return nil, nil, fmt.Errorf("parse manifest: %w", err)
		}
		delete(files, "manifest.json")
	}

	return files, manifest, nil
}

// ManifestEntry maps archive paths back to original filesystem paths.
type ManifestEntry struct {
	Provider string `json:"provider"`
	ArchPath string `json:"arch_path"`
	OrigPath string `json:"orig_path"`
}

// sanitizeMetadataPath strips absolute filesystem prefixes from per-project
// paths before writing FindingSummary.File into unencrypted metadata.json.
// Global relative paths (e.g. "settings.json") are returned unchanged.
func sanitizeMetadataPath(p string, projectPaths []string) string {
	if !filepath.IsAbs(p) {
		return p
	}
	cleanP := filepath.Clean(p)
	for _, proj := range projectPaths {
		expanded := expandHomePath(proj)
		cleanProj := filepath.Clean(expanded)
		if rel, err := filepath.Rel(cleanProj, cleanP); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.ToSlash(filepath.Join("<project>", rel))
		}
	}
	return filepath.ToSlash(filepath.Join("<project>", filepath.Base(cleanP)))
}
