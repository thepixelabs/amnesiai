// Package copilot implements the amnesiai Provider for the GitHub Copilot CLI
// under ~/.copilot/ (or $COPILOT_HOME).
//
// Backed-up top-level files under ~/.copilot/:
//   - settings.json            user-editable settings
//   - config.json              app state including trustedFolders + allowed_urls
//   - mcp-config.json          MCP server configuration
//   - lsp-config.json          Language Server Protocol configuration
//   - permissions-config.json  per-project saved tool/directory permissions
//   - providers.json           BYOK LLM provider and model registry
//
// Backed-up subdirectories under ~/.copilot/:
//   - agents/                  custom agents (*.md)
//   - instructions/            personal instruction files (*.md)
//   - skills/                  user-authored skills (non-hidden)
//   - hooks/                   user-level hook definitions/scripts (non-hidden)
//   - extensions/              personal CLI extensions (non-hidden)
//
// Per-project files (for each path in ProjectPaths):
//   - <project>/.github/copilot-instructions.md
//   - <project>/.github/instructions/*.md
//   - <project>/.github/agents/*.md
//   - <project>/.github/skills/**
//   - <project>/.github/hooks/**
//
// Excluded: command-history-state.json, logs/, session-state/, ide/,
// installed-plugins/, session-store.db*, vscode.session.metadata.cache.json,
// and any sensitive/credential-named file.
package copilot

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
	"settings.json":           true,
	"config.json":             true,
	"mcp-config.json":         true,
	"lsp-config.json":         true,
	"permissions-config.json": true,
	"providers.json":          true,
}

var allowedTopLevelDirs = map[string]func(rel string) bool{
	"agents":       fsutil.IsMarkdown,
	"instructions": fsutil.IsMarkdown,
	"skills":       fsutil.NotHidden,
	"hooks":        fsutil.NotHidden,
	"extensions":   fsutil.NotHidden,
}

var projectGithubSubdirs = map[string]func(rel string) bool{
	"agents":       fsutil.IsMarkdown,
	"instructions": fsutil.IsMarkdown,
	"skills":       fsutil.NotHidden,
	"hooks":        fsutil.NotHidden,
}

// isSensitiveFile applies shared credential filtering plus Copilot's extra
// non-markdown "key" substring guard.
func isSensitiveFile(name string) bool {
	if fsutil.IsCredentialFilename(name) {
		return true
	}
	lower := strings.ToLower(name)
	if !strings.HasSuffix(lower, ".md") && strings.Contains(lower, "key") {
		return true
	}
	return false
}

func baseDir() (string, error) {
	if v := os.Getenv("COPILOT_HOME"); v != "" {
		return fsutil.ExpandHome(v), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("copilot: home dir: %w", err)
	}
	return filepath.Join(home, ".copilot"), nil
}

// Compile-time assertion: *Provider must satisfy the provider.Provider interface.
var _ provider.Provider = (*Provider)(nil)

// Provider implements provider.Provider for GitHub Copilot CLI.
type Provider struct {
	base          string
	projectPaths  []string
	topLevelFiles map[string]bool
}

func init() {
	provider.RegisterFactory("copilot", func(o provider.ProviderOpts) (provider.Provider, error) {
		dir, err := baseDir()
		if err != nil {
			return nil, err
		}
		return &Provider{
			base:          dir,
			projectPaths:  o.ProjectPaths,
			topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, o.Overrides["copilot"]),
		}, nil
	})
}

// New returns a new Copilot Provider with no project paths.
func New() (*Provider, error) {
	dir, err := baseDir()
	if err != nil {
		return nil, err
	}
	return &Provider{
		base:          dir,
		topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, provider.ProviderOverride{}),
	}, nil
}

// NewWithBaseDir returns a Provider targeting an explicit base directory.
func NewWithBaseDir(base string) *Provider {
	return &Provider{
		base:          base,
		topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, provider.ProviderOverride{}),
	}
}

// NewWithProjects returns a Provider targeting base and projectPaths.
func NewWithProjects(base string, projectPaths []string) *Provider {
	return &Provider{
		base:          base,
		projectPaths:  projectPaths,
		topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, provider.ProviderOverride{}),
	}
}

func (p *Provider) Name() string    { return "copilot" }
func (p *Provider) BaseDir() string { return p.base }

// Discover returns absolute paths of all in-scope files.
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
			log.Printf("copilot: discover project %s: %v", proj, err)
			continue
		}
		paths = append(paths, projPaths...)
	}
	return paths, nil
}

func (p *Provider) discoverGlobal() ([]string, error) {
	if _, err := os.Lstat(p.base); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, fmt.Errorf("copilot: stat base dir: %w", err)
	}

	var paths []string
	entries, err := os.ReadDir(p.base)
	if err != nil {
		return nil, fmt.Errorf("copilot: read base dir: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(p.base, name)

		info, err := os.Stat(full)
		if err != nil {
			log.Printf("copilot: discover: stat %s: %v", name, err)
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
			wrappedPred := func(rel string) bool {
				return !isSensitiveFile(filepath.Base(rel)) && pred(rel)
			}
			subPaths, werr := fsutil.WalkSubdir(full, p.base, "copilot", wrappedPred, nil)
			if werr != nil {
				log.Printf("copilot: discover %s/: %v", name, werr)
				continue
			}
			paths = append(paths, subPaths...)
			continue
		}

		if isSensitiveFile(name) || fsutil.IsJunkFile(name) || !p.topLevelFiles[name] {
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
		log.Printf("copilot: project path does not exist, skipping: %s", proj)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat project dir %s: %w", proj, err)
	}
	if !info.IsDir() {
		log.Printf("copilot: project path is not a directory, skipping: %s", proj)
		return nil, nil
	}

	var paths []string
	instructions := filepath.Join(proj, ".github", "copilot-instructions.md")
	if fsutil.FileOrSymlinkToFileExists(instructions) {
		paths = append(paths, instructions)
	}

	ghDir := filepath.Join(proj, ".github")
	if fsutil.DirExists(ghDir) {
		for sub, pred := range projectGithubSubdirs {
			subDir := filepath.Join(ghDir, sub)
			if !fsutil.DirExists(subDir) {
				continue
			}
			wrappedPred := func(rel string) bool {
				return !isSensitiveFile(filepath.Base(rel)) && pred(rel)
			}
			subPaths, werr := fsutil.WalkSubdir(subDir, ghDir, "copilot", wrappedPred, nil)
			if werr != nil {
				log.Printf("copilot: discover project %s/.github/%s: %v", proj, sub, werr)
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
			log.Printf("copilot: read: skipping %s: %v", abs, err)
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

// Restore writes snapshot files back to disk.
func (p *Provider) Restore(snapshot map[string][]byte) error {
	return p.RestoreTo("", snapshot)
}

// RestoreTo writes snapshot files, re-rooting under root when non-empty.
func (p *Provider) RestoreTo(root string, snapshot map[string][]byte) error {
	for key, data := range snapshot {
		base := filepath.Base(key)
		if isSensitiveFile(base) || fsutil.IsJunkFile(base) {
			log.Printf("copilot: restore: skipping sensitive file %s", key)
			continue
		}
		dest := p.absPath(key)
		if dest == "" {
			log.Printf("copilot: restore: skipping unrecognised key %q", key)
			continue
		}
		if !fsutil.IsUnder(dest, p.base) && !fsutil.IsUnderAny(dest, p.projectPaths) {
			log.Printf("copilot: restore: rejecting path traversal attempt: %q", key)
			continue
		}
		dest = fsutil.RerootPath(root, dest)
		if err := fsutil.AtomicWrite(dest, data); err != nil {
			return fmt.Errorf("copilot: restore %s: %w", key, err)
		}
	}
	return nil
}

func (p *Provider) relKey(abs string) string {
	rel, err := filepath.Rel(p.base, abs)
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
		return filepath.Join(p.base, key)
	}
	pred, ok := allowedTopLevelDirs[parts[0]]
	if !ok || !pred(key) {
		return ""
	}
	return filepath.Join(p.base, key)
}

func validateProjectKey(key string) string {
	slashed := filepath.ToSlash(filepath.Clean(key))
	idx := strings.LastIndex(slashed, "/.github/")
	if idx < 0 {
		return ""
	}
	relUnderGH := slashed[idx+len("/.github/"):]
	if relUnderGH == "copilot-instructions.md" {
		return key
	}
	parts := strings.SplitN(relUnderGH, "/", 2)
	if len(parts) != 2 {
		return ""
	}
	pred, ok := projectGithubSubdirs[parts[0]]
	if !ok || !pred(relUnderGH) {
		return ""
	}
	return key
}
