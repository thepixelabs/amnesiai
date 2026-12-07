// Package codex implements the amnesiai Provider for OpenAI Codex CLI
// configuration under ~/.codex/ (or $CODEX_HOME).
//
// Backed-up top-level files under ~/.codex/:
//   - config.toml            top-level Codex CLI configuration
//   - <profile>.config.toml  isolated named profile configurations
//   - AGENTS.md              custom global instructions
//   - AGENTS.override.md     global instruction overrides
//   - instructions.md        legacy instructions file
//   - hooks.json             global hook definitions
//
// Backed-up subdirectories under ~/.codex/:
//   - agents/*.toml          user-authored agent definitions
//   - rules/*.rules          behavioural rule files
//   - memories/**            durable Codex memory files
//   - skills/**              user-authored skills (excludes hidden dirs like .system/)
//   - hooks/**               managed hook scripts (excludes __pycache__/ and *.pyc)
//
// Per-project files (for each path in ProjectPaths):
//   - <project>/AGENTS.md
//   - <project>/AGENTS.override.md
//   - <project>/.codex/config.toml
//   - <project>/.codex/rules/*.rules
package codex

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/thepixelabs/amnesiai/internal/provider"
	"github.com/thepixelabs/amnesiai/internal/provider/fsutil"
)

var defaultTopLevelFiles = map[string]bool{
	"config.toml":        true,
	"AGENTS.md":          true,
	"AGENTS.override.md": true,
	"instructions.md":    true,
	"hooks.json":         true,
}

var allowedTopLevelDirs = map[string]func(rel string) bool{
	"agents": func(rel string) bool {
		return fsutil.NotHidden(rel) && strings.HasSuffix(strings.ToLower(filepath.Base(rel)), ".toml")
	},
	"rules": func(rel string) bool {
		return fsutil.NotHidden(rel) && strings.HasSuffix(strings.ToLower(filepath.Base(rel)), ".rules")
	},
	"memories": fsutil.NotHidden,
	"skills":   fsutil.NotHidden,
	"hooks":    fsutil.NotHidden,
}

func isAllowedTopLevelFile(allowlist map[string]bool, name string) bool {
	if allowlist[name] {
		return true
	}
	// Support named Codex CLI profiles (<profile>.config.toml).
	if !fsutil.IsJunkFile(name) && strings.HasSuffix(name, ".config.toml") && len(name) > len(".config.toml") {
		return true
	}
	return false
}

func resolveBaseDir() (string, error) {
	if v := os.Getenv("CODEX_HOME"); v != "" {
		return fsutil.ExpandHome(v), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("codex: cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".codex"), nil
}

// Compile-time assertion: *Provider must satisfy the provider.Provider interface.
var _ provider.Provider = (*Provider)(nil)

// Provider implements provider.Provider for OpenAI Codex CLI.
type Provider struct {
	baseDir       string
	projectPaths  []string
	topLevelFiles map[string]bool
}

func init() {
	provider.RegisterFactory("codex", func(o provider.ProviderOpts) (provider.Provider, error) {
		baseDir, err := resolveBaseDir()
		if err != nil {
			return nil, err
		}
		return &Provider{
			baseDir:       baseDir,
			projectPaths:  o.ProjectPaths,
			topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, o.Overrides["codex"]),
		}, nil
	})
}

// New returns a new Codex Provider targeting $CODEX_HOME or ~/.codex/.
func New() (*Provider, error) {
	baseDir, err := resolveBaseDir()
	if err != nil {
		return nil, err
	}
	return &Provider{
		baseDir:       baseDir,
		topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, provider.ProviderOverride{}),
	}, nil
}

// NewWithBaseDir returns a Provider targeting an explicit base directory.
func NewWithBaseDir(baseDir string) *Provider {
	return &Provider{
		baseDir:       baseDir,
		topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, provider.ProviderOverride{}),
	}
}

// NewWithProjects returns a Provider targeting baseDir and projectPaths.
func NewWithProjects(baseDir string, projectPaths []string) *Provider {
	return &Provider{
		baseDir:       baseDir,
		projectPaths:  projectPaths,
		topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, provider.ProviderOverride{}),
	}
}

// NewWithBaseDirOverrides returns a Provider with overrides applied.
func NewWithBaseDirOverrides(baseDir string, ov provider.ProviderOverride) *Provider {
	return &Provider{
		baseDir:       baseDir,
		topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, ov),
	}
}

func (p *Provider) Name() string    { return "codex" }
func (p *Provider) BaseDir() string { return p.baseDir }

// Discover returns absolute paths of all files managed by this provider.
func (p *Provider) Discover() ([]string, error) {
	var paths []string

	globalPaths, err := p.discoverGlobal()
	if err != nil {
		return nil, err
	}
	paths = append(paths, globalPaths...)

	for _, proj := range p.projectPaths {
		projPaths, err := p.discoverProject(proj)
		if err != nil {
			log.Printf("codex: discover project %s: %v", proj, err)
			continue
		}
		paths = append(paths, projPaths...)
	}
	return paths, nil
}

func (p *Provider) discoverGlobal() ([]string, error) {
	if _, err := os.Lstat(p.baseDir); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("codex: stat base dir: %w", err)
	}

	var paths []string
	entries, err := os.ReadDir(p.baseDir)
	if err != nil {
		return nil, fmt.Errorf("codex: read base dir: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(p.baseDir, name)

		info, err := os.Stat(full)
		if err != nil {
			log.Printf("codex: discover: stat %s: %v", name, err)
			continue
		}
		if info.IsDir() {
			if linfo, lerr := os.Lstat(full); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
				continue
			}
			pred, ok := allowedTopLevelDirs[name]
			if !ok {
				continue
			}
			subPaths, werr := fsutil.WalkSubdir(full, p.baseDir, "codex", pred, nil)
			if werr != nil {
				log.Printf("codex: discover %s/: %v", name, werr)
				continue
			}
			paths = append(paths, subPaths...)
			continue
		}

		if fsutil.IsCredentialFilename(name) || fsutil.IsJunkFile(name) {
			continue
		}
		if !isAllowedTopLevelFile(p.topLevelFiles, name) {
			continue
		}
		paths = append(paths, full)
	}
	return paths, nil
}

func (p *Provider) discoverProject(proj string) ([]string, error) {
	proj = fsutil.ExpandHome(proj)
	info, err := os.Lstat(proj)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat project dir %s: %w", proj, err)
	}
	if !info.IsDir() {
		return nil, nil
	}

	var paths []string
	for _, candidate := range []string{
		filepath.Join(proj, "AGENTS.md"),
		filepath.Join(proj, "AGENTS.override.md"),
		filepath.Join(proj, ".codex", "config.toml"),
	} {
		if fsutil.FileOrSymlinkToFileExists(candidate) {
			paths = append(paths, candidate)
		}
	}

	codexDir := filepath.Join(proj, ".codex")
	rulesDir := filepath.Join(codexDir, "rules")
	if fsutil.DirExists(rulesDir) {
		subPaths, werr := fsutil.WalkSubdir(rulesDir, codexDir, "codex", allowedTopLevelDirs["rules"], nil)
		if werr != nil {
			log.Printf("codex: discover project %s/.codex/rules: %v", proj, werr)
		} else {
			paths = append(paths, subPaths...)
		}
	}
	return paths, nil
}

// Read returns current on-disk contents keyed by relative path for global files
// and absolute path for per-project files.
func (p *Provider) Read() (map[string][]byte, error) {
	absPaths, err := p.Discover()
	if err != nil {
		return nil, err
	}
	snapshot := make(map[string][]byte, len(absPaths))
	for _, abs := range absPaths {
		data, err := os.ReadFile(abs)
		if err != nil {
			log.Printf("codex: read: skipping %s: %v", abs, err)
			continue
		}
		snapshot[p.relKey(abs)] = data
	}
	return snapshot, nil
}

// Diff compares snapshot against current on-disk state.
func (p *Provider) Diff(snapshot map[string][]byte) ([]provider.DiffEntry, error) {
	current, err := p.Read()
	if err != nil {
		return nil, err
	}
	return fsutil.DiffSnapshots(current, snapshot), nil
}

// Restore writes snapshot files back under ~/.codex/.
func (p *Provider) Restore(snapshot map[string][]byte) error {
	return p.RestoreTo("", snapshot)
}

// RestoreTo writes snapshot files, enforcing the same allowlist Discover uses.
func (p *Provider) RestoreTo(root string, snapshot map[string][]byte) error {
	for key, data := range snapshot {
		base := filepath.Base(key)
		if fsutil.IsCredentialFilename(base) || fsutil.IsJunkFile(base) {
			log.Printf("codex: restore: skipping excluded file %s", key)
			continue
		}
		dest := p.absPath(key)
		if dest == "" {
			log.Printf("codex: restore: skipping non-allowlisted path %s", key)
			continue
		}
		if !fsutil.IsUnder(dest, p.baseDir) && !fsutil.IsUnderAny(dest, p.projectPaths) {
			log.Printf("codex: restore: rejecting path traversal attempt: %s", key)
			continue
		}
		dest = fsutil.RerootPath(root, dest)
		if err := fsutil.AtomicWrite(dest, data); err != nil {
			return fmt.Errorf("codex: restore %s: %w", key, err)
		}
	}
	return nil
}

func (p *Provider) relKey(abs string) string {
	rel, err := filepath.Rel(p.baseDir, abs)
	if err == nil && !strings.HasPrefix(rel, "..") {
		return rel
	}
	return abs
}

func (p *Provider) absPath(key string) string {
	if filepath.IsAbs(key) {
		return validateProjectKey(key)
	}
	parts := strings.SplitN(key, string(filepath.Separator), 2)
	if len(parts) == 1 {
		if !isAllowedTopLevelFile(p.topLevelFiles, key) {
			return ""
		}
		return filepath.Join(p.baseDir, key)
	}
	pred, ok := allowedTopLevelDirs[parts[0]]
	if !ok || !pred(key) {
		return ""
	}
	return filepath.Join(p.baseDir, key)
}

func validateProjectKey(key string) string {
	slashed := filepath.ToSlash(filepath.Clean(key))
	base := filepath.Base(slashed)
	if base == "AGENTS.md" || base == "AGENTS.override.md" {
		return key
	}
	idx := strings.LastIndex(slashed, "/.codex/")
	if idx < 0 {
		return ""
	}
	relUnderCodex := slashed[idx+len("/.codex/"):]
	if relUnderCodex == "config.toml" {
		return key
	}
	if strings.HasPrefix(relUnderCodex, "rules/") && allowedTopLevelDirs["rules"](relUnderCodex) {
		return key
	}
	return ""
}
