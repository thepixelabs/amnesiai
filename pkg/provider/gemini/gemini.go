// Package gemini implements the amnesiai Provider for Gemini CLI and Antigravity
// configuration under ~/.gemini/ (or $GEMINI_CLI_HOME/.gemini).
//
// Backed-up top-level files under ~/.gemini/:
//   - settings.json        (model prefs, MCP config, custom instructions)
//   - GEMINI.md            (global custom instructions)
//   - projects.json        (which project paths the user has trusted)
//   - trustedFolders.json  (per-folder trust)
//
// Backed-up subdirectories under ~/.gemini/ (recursive, non-hidden, non-credential):
//   - themes/              user-authored UI themes
//   - agents/              Gemini CLI subagent definitions
//   - commands/            Gemini CLI slash commands
//   - extensions/          user-installed CLI extensions (skips .git/)
//   - skills/              Gemini CLI skills
//   - hooks/               Gemini CLI hook scripts
//   - policies/            Gemini CLI policy rules
//   - config/              Antigravity user config (config.json, mcp_config.json,
//     agents/, rules/, skills/, projects/, sidecars/; skips plugins/)
//   - antigravity-cli/     only settings.json (excludes tokens, brain/, crashes/, cache/, DBs)
//
// Per-project files (for each path in ProjectPaths):
//   - <project>/GEMINI.md
//   - <project>/.gemini/settings.json
//   - <project>/.gemini/{agents,commands,skills,hooks,policies}/
package gemini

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
	"settings.json":       true,
	"GEMINI.md":           true,
	"projects.json":       true,
	"trustedFolders.json": true,
}

var allowedTopLevelDirs = map[string]func(rel string) bool{
	"themes":          fsutil.NotHidden,
	"agents":          fsutil.NotHidden,
	"commands":        fsutil.NotHidden,
	"extensions":      fsutil.NotHidden,
	"skills":          fsutil.NotHidden,
	"hooks":           fsutil.NotHidden,
	"policies":        fsutil.NotHidden,
	"config":          isAllowedAntigravityConfig,
	"antigravity-cli": isAllowedAntigravityCLI,
}

var projectSubdirs = map[string]func(rel string) bool{
	"agents":   fsutil.NotHidden,
	"commands": fsutil.NotHidden,
	"skills":   fsutil.NotHidden,
	"hooks":    fsutil.NotHidden,
	"policies": fsutil.NotHidden,
}

var allowedConfigTopFiles = map[string]bool{
	"config.json":     true,
	"mcp_config.json": true,
}

var allowedConfigSubdirs = map[string]bool{
	"agents":   true,
	"rules":    true,
	"skills":   true,
	"projects": true,
	"sidecars": true,
}

func isAllowedAntigravityConfig(rel string) bool {
	if !fsutil.NotHidden(rel) {
		return false
	}
	slashed := filepath.ToSlash(rel)
	rest, ok := strings.CutPrefix(slashed, "config/")
	if !ok {
		return false
	}
	parts := strings.SplitN(rest, "/", 2)
	if len(parts) == 1 {
		return allowedConfigTopFiles[parts[0]]
	}
	return allowedConfigSubdirs[parts[0]]
}

func isAllowedAntigravityCLI(rel string) bool {
	return filepath.ToSlash(rel) == "antigravity-cli/settings.json"
}

func skipGlobalSubdir(rel string) bool {
	slashed := filepath.ToSlash(rel)
	if rest, ok := strings.CutPrefix(slashed, "config/"); ok {
		top := strings.SplitN(rest, "/", 2)[0]
		return !allowedConfigSubdirs[top]
	}
	if strings.HasPrefix(slashed, "antigravity-cli/") {
		// Never descend into subdirectories of antigravity-cli/ (brain, cache, crashes, bin, etc.).
		return true
	}
	return false
}

func resolveBaseDir() (string, error) {
	if v := os.Getenv("GEMINI_CLI_HOME"); v != "" {
		v = fsutil.ExpandHome(v)
		if filepath.Base(filepath.Clean(v)) == ".gemini" {
			return v, nil
		}
		return filepath.Join(v, ".gemini"), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("gemini: cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".gemini"), nil
}

// Compile-time assertion: *Provider must satisfy the provider.Provider interface.
var _ provider.Provider = (*Provider)(nil)

// Provider implements provider.Provider for Gemini CLI & Antigravity.
type Provider struct {
	baseDir       string
	projectPaths  []string
	topLevelFiles map[string]bool
}

func init() {
	provider.RegisterFactory("gemini", func(o provider.ProviderOpts) (provider.Provider, error) {
		baseDir, err := resolveBaseDir()
		if err != nil {
			return nil, err
		}
		return &Provider{
			baseDir:       baseDir,
			projectPaths:  o.ProjectPaths,
			topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, o.Overrides["gemini"]),
		}, nil
	})
}

// New returns a new Gemini Provider targeting ~/.gemini/ (or $GEMINI_CLI_HOME/.gemini).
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

func (p *Provider) Name() string    { return "gemini" }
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
			log.Printf("gemini: discover project %s: %v", proj, err)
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
		return nil, fmt.Errorf("gemini: stat base dir: %w", err)
	}

	var paths []string
	entries, err := os.ReadDir(p.baseDir)
	if err != nil {
		return nil, fmt.Errorf("gemini: read base dir: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(p.baseDir, name)

		info, err := os.Stat(full)
		if err != nil {
			log.Printf("gemini: discover: stat %s: %v", name, err)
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
			subPaths, werr := fsutil.WalkSubdir(full, p.baseDir, "gemini", pred, skipGlobalSubdir)
			if werr != nil {
				log.Printf("gemini: discover %s/: %v", name, werr)
				continue
			}
			paths = append(paths, subPaths...)
			continue
		}

		if fsutil.IsCredentialFilename(name) || !p.topLevelFiles[name] {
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
		filepath.Join(proj, "GEMINI.md"),
		filepath.Join(proj, ".gemini", "settings.json"),
	} {
		if fsutil.FileOrSymlinkToFileExists(candidate) {
			paths = append(paths, candidate)
		}
	}

	gemDir := filepath.Join(proj, ".gemini")
	if fsutil.DirExists(gemDir) {
		for sub, pred := range projectSubdirs {
			subDir := filepath.Join(gemDir, sub)
			if !fsutil.DirExists(subDir) {
				continue
			}
			subPaths, werr := fsutil.WalkSubdir(subDir, gemDir, "gemini", pred, nil)
			if werr != nil {
				log.Printf("gemini: discover project %s/.gemini/%s: %v", proj, sub, werr)
				continue
			}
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
			log.Printf("gemini: read: skipping %s: %v", abs, err)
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

// Restore writes snapshot files back to ~/.gemini/.
func (p *Provider) Restore(snapshot map[string][]byte) error {
	return p.RestoreTo("", snapshot)
}

// RestoreTo writes snapshot files, re-rooting under root when non-empty.
func (p *Provider) RestoreTo(root string, snapshot map[string][]byte) error {
	for key, data := range snapshot {
		if fsutil.IsCredentialFilename(filepath.Base(key)) {
			log.Printf("gemini: restore: skipping credential file %s", key)
			continue
		}
		dest := p.absPath(key)
		if dest == "" {
			log.Printf("gemini: restore: skipping non-allowlisted path %s", key)
			continue
		}
		if !fsutil.IsUnder(dest, p.baseDir) && !fsutil.IsUnderAny(dest, p.projectPaths) {
			log.Printf("gemini: restore: rejecting path traversal attempt: %s", key)
			continue
		}
		dest = fsutil.RerootPath(root, dest)
		if err := fsutil.AtomicWrite(dest, data); err != nil {
			return fmt.Errorf("gemini: restore %s: %w", key, err)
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
	if filepath.Base(slashed) == "GEMINI.md" {
		return key
	}
	idx := strings.LastIndex(slashed, "/.gemini/")
	if idx < 0 {
		return ""
	}
	relUnderGemini := slashed[idx+len("/.gemini/"):]
	if relUnderGemini == "settings.json" {
		return key
	}
	parts := strings.SplitN(relUnderGemini, "/", 2)
	if len(parts) != 2 {
		return ""
	}
	pred, ok := projectSubdirs[parts[0]]
	if !ok || !pred(relUnderGemini) {
		return ""
	}
	return key
}
