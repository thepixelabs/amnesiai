// Package opencode implements the amnesiai Provider for OpenCode configuration
// under ~/.config/opencode/ (or $OPENCODE_CONFIG_DIR / $XDG_CONFIG_HOME/opencode).
//
// Backed-up top-level files:
//   - opencode.json   main configuration
//   - opencode.jsonc  JSON-with-comments configuration
//   - AGENTS.md       global custom instructions
//   - tui.json        TUI preferences
//
// Backed-up subdirectories:
//   - agents/         custom subagent definitions (*.md)
//   - commands/       custom slash commands (*.md)
//   - skills/         custom skills (non-hidden)
//
// Per-project files (for each path in ProjectPaths):
//   - <project>/opencode.json
//   - <project>/opencode.jsonc
//   - <project>/.opencode/{agents,commands,skills}/
//
// Excluded: node_modules/, package.json, package-lock.json, *.bak*,
// *.yours-backup*, agents-backup-*, hidden/credential files.
package opencode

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
	"opencode.json":  true,
	"opencode.jsonc": true,
	"AGENTS.md":      true,
	"tui.json":       true,
}

var allowedTopLevelDirs = map[string]func(rel string) bool{
	"agents":   fsutil.IsMarkdown,
	"commands": fsutil.IsMarkdown,
	"skills":   fsutil.NotHidden,
}

func resolveBaseDir() (string, error) {
	if v := os.Getenv("OPENCODE_CONFIG_DIR"); v != "" {
		return fsutil.ExpandHome(v), nil
	}
	if xdg := os.Getenv("XDG_CONFIG_HOME"); xdg != "" {
		return filepath.Join(fsutil.ExpandHome(xdg), "opencode"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("opencode: cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".config", "opencode"), nil
}

var _ provider.Provider = (*Provider)(nil)

// Provider implements provider.Provider for OpenCode.
type Provider struct {
	baseDir       string
	projectPaths  []string
	topLevelFiles map[string]bool
}

func init() {
	provider.RegisterFactory("opencode", func(o provider.ProviderOpts) (provider.Provider, error) {
		baseDir, err := resolveBaseDir()
		if err != nil {
			return nil, err
		}
		return &Provider{
			baseDir:       baseDir,
			projectPaths:  o.ProjectPaths,
			topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, o.Overrides["opencode"]),
		}, nil
	})
}

// New returns a new OpenCode Provider.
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

func (p *Provider) Name() string    { return "opencode" }
func (p *Provider) BaseDir() string { return p.baseDir }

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
			log.Printf("opencode: discover project %s: %v", proj, err)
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
		return nil, fmt.Errorf("opencode: stat base dir: %w", err)
	}

	var paths []string
	entries, err := os.ReadDir(p.baseDir)
	if err != nil {
		return nil, fmt.Errorf("opencode: read base dir: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(p.baseDir, name)
		info, err := os.Stat(full)
		if err != nil {
			log.Printf("opencode: discover: stat %s: %v", name, err)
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
			subPaths, werr := fsutil.WalkSubdir(full, p.baseDir, "opencode", pred, nil)
			if werr != nil {
				log.Printf("opencode: discover %s/: %v", name, werr)
				continue
			}
			paths = append(paths, subPaths...)
			continue
		}
		if fsutil.IsCredentialFilename(name) || fsutil.IsJunkFile(name) || !p.topLevelFiles[name] {
			continue
		}
		paths = append(paths, full)
	}
	return paths, nil
}

func (p *Provider) discoverProject(proj string) ([]string, error) {
	proj = fsutil.ExpandHome(proj)
	info, err := os.Lstat(proj)
	if os.IsNotExist(err) || err != nil || !info.IsDir() {
		return nil, nil
	}

	var paths []string
	for _, candidate := range []string{
		filepath.Join(proj, "opencode.json"),
		filepath.Join(proj, "opencode.jsonc"),
	} {
		if fsutil.FileOrSymlinkToFileExists(candidate) {
			paths = append(paths, candidate)
		}
	}

	ocDir := filepath.Join(proj, ".opencode")
	if fsutil.DirExists(ocDir) {
		for sub, pred := range allowedTopLevelDirs {
			subDir := filepath.Join(ocDir, sub)
			if !fsutil.DirExists(subDir) {
				continue
			}
			subPaths, werr := fsutil.WalkSubdir(subDir, ocDir, "opencode", pred, nil)
			if werr != nil {
				log.Printf("opencode: discover project %s/.opencode/%s: %v", proj, sub, werr)
				continue
			}
			paths = append(paths, subPaths...)
		}
	}
	return paths, nil
}

func (p *Provider) Read() (map[string][]byte, error) {
	absPaths, err := p.Discover()
	if err != nil {
		return nil, err
	}
	snapshot := make(map[string][]byte, len(absPaths))
	for _, abs := range absPaths {
		data, err := os.ReadFile(abs)
		if err != nil {
			log.Printf("opencode: read: skipping %s: %v", abs, err)
			continue
		}
		snapshot[p.relKey(abs)] = data
	}
	return snapshot, nil
}

func (p *Provider) Diff(snapshot map[string][]byte) ([]provider.DiffEntry, error) {
	current, err := p.Read()
	if err != nil {
		return nil, err
	}
	return fsutil.DiffSnapshots(current, snapshot), nil
}

func (p *Provider) Restore(snapshot map[string][]byte) error {
	return p.RestoreTo("", snapshot)
}

func (p *Provider) RestoreTo(root string, snapshot map[string][]byte) error {
	for key, data := range snapshot {
		base := filepath.Base(key)
		if fsutil.IsCredentialFilename(base) || fsutil.IsJunkFile(base) {
			log.Printf("opencode: restore: skipping excluded file %s", key)
			continue
		}
		dest := p.absPath(key)
		if dest == "" {
			log.Printf("opencode: restore: skipping non-allowlisted path %s", key)
			continue
		}
		if !fsutil.IsUnder(dest, p.baseDir) && !fsutil.IsUnderAny(dest, p.projectPaths) {
			log.Printf("opencode: restore: rejecting path traversal attempt: %s", key)
			continue
		}
		dest = fsutil.RerootPath(root, dest)
		if err := fsutil.AtomicWrite(dest, data); err != nil {
			return fmt.Errorf("opencode: restore %s: %w", key, err)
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
		if !p.topLevelFiles[key] {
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
	if base == "opencode.json" || base == "opencode.jsonc" {
		return key
	}
	idx := strings.LastIndex(slashed, "/.opencode/")
	if idx < 0 {
		return ""
	}
	rel := slashed[idx+len("/.opencode/"):]
	parts := strings.SplitN(rel, "/", 2)
	if len(parts) != 2 {
		return ""
	}
	pred, ok := allowedTopLevelDirs[parts[0]]
	if !ok || !pred(rel) {
		return ""
	}
	return key
}
