// Package claude implements the amnesiai Provider for Claude Code configuration.
//
// Base directory: $CLAUDE_CONFIG_DIR when set, otherwise ~/.claude/.
//
// Global files backed up from ~/.claude/:
//   - CLAUDE.md
//   - settings.json
//   - keybindings.json (if present)
//
// Global directories backed up from ~/.claude/ (recursively):
//   - agents/        user-authored subagents (*.md)
//   - commands/      user-authored slash commands (*.md)
//   - rules/         user-authored path-scoped rules (*.md)
//   - hooks/         user-authored hook scripts (non-hidden, excludes __pycache__/ and *.pyc)
//   - agent-memory/  persistent per-agent memory files (non-hidden)
//   - skills/        user-authored agent skills (non-hidden; excludes .trash/ and synced/)
//
// Per-project files backed up for each path in ProjectPaths:
//   - <project>/CLAUDE.md
//   - <project>/.mcp.json
//   - <project>/.claude/settings.json (NOT settings.local.json — machine-specific)
//   - <project>/.claude/{agents,commands,rules,skills,hooks}/
//
// Everything else under ~/.claude/ is ignored (projects/, todos/, ide/,
// statsig/, plugins/, sessions/, paste-cache/, file-history/, shell-snapshots/,
// telemetry/, daemon/, history.jsonl, .credentials.json, .oauth-token).
package claude

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/thepixelabs/amnesiai/internal/provider"
	"github.com/thepixelabs/amnesiai/internal/provider/fsutil"
)

var defaultGlobalAllowlist = map[string]bool{
	"CLAUDE.md":        true,
	"settings.json":    true,
	"keybindings.json": true,
}

var allowedSubdirs = map[string]func(rel string) bool{
	"agents":       fsutil.IsMarkdown,
	"commands":     fsutil.IsMarkdown,
	"rules":        fsutil.IsMarkdown,
	"hooks":        fsutil.NotHidden,
	"agent-memory": fsutil.NotHidden,
	"skills":       isAllowedSkillFile,
}

var projectSubdirs = map[string]func(rel string) bool{
	"agents":   fsutil.IsMarkdown,
	"commands": fsutil.IsMarkdown,
	"rules":    fsutil.IsMarkdown,
	"hooks":    fsutil.NotHidden,
	"skills":   fsutil.NotHidden,
}

func isAllowedSkillFile(rel string) bool {
	if !fsutil.NotHidden(rel) {
		return false
	}
	slashed := filepath.ToSlash(rel)
	// Exclude Anthropic's cloud-synced skill cache bucket (skills/synced/<org>_<user>/...).
	if slashed == "skills/synced" || strings.HasPrefix(slashed, "skills/synced/") {
		return false
	}
	return true
}

func skipGlobalSubdir(rel string) bool {
	return filepath.ToSlash(rel) == "skills/synced"
}

func resolveBaseDir() (string, error) {
	if v := os.Getenv("CLAUDE_CONFIG_DIR"); v != "" {
		return fsutil.ExpandHome(v), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("claude: cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".claude"), nil
}

// Compile-time assertion: *Provider must satisfy the provider.Provider interface.
var _ provider.Provider = (*Provider)(nil)

// Provider implements provider.Provider for Claude Code.
type Provider struct {
	baseDir         string
	projectPaths    []string
	globalAllowlist map[string]bool
}

func init() {
	provider.RegisterFactory("claude", func(o provider.ProviderOpts) (provider.Provider, error) {
		baseDir, err := resolveBaseDir()
		if err != nil {
			return nil, err
		}
		return &Provider{
			baseDir:         baseDir,
			projectPaths:    o.ProjectPaths,
			globalAllowlist: fsutil.ApplyOverride(defaultGlobalAllowlist, o.Overrides["claude"]),
		}, nil
	})
}

// New returns a new Claude Provider targeting $CLAUDE_CONFIG_DIR or ~/.claude/.
func New() (*Provider, error) {
	baseDir, err := resolveBaseDir()
	if err != nil {
		return nil, err
	}
	return &Provider{
		baseDir:         baseDir,
		globalAllowlist: fsutil.ApplyOverride(defaultGlobalAllowlist, provider.ProviderOverride{}),
	}, nil
}

// NewWithBaseDir returns a Provider targeting an explicit base directory.
func NewWithBaseDir(baseDir string) *Provider {
	return &Provider{
		baseDir:         baseDir,
		globalAllowlist: fsutil.ApplyOverride(defaultGlobalAllowlist, provider.ProviderOverride{}),
	}
}

// NewWithProjects returns a Provider targeting baseDir and the given projectPaths.
func NewWithProjects(baseDir string, projectPaths []string) *Provider {
	return &Provider{
		baseDir:         baseDir,
		projectPaths:    projectPaths,
		globalAllowlist: fsutil.ApplyOverride(defaultGlobalAllowlist, provider.ProviderOverride{}),
	}
}

func (p *Provider) Name() string    { return "claude" }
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
			log.Printf("claude: discover project %s: %v", proj, err)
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
		return nil, fmt.Errorf("claude: stat base dir: %w", err)
	}

	var paths []string
	entries, err := os.ReadDir(p.baseDir)
	if err != nil {
		return nil, fmt.Errorf("claude: read base dir: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(p.baseDir, name)

		info, err := os.Stat(full)
		if err != nil {
			log.Printf("claude: discover global: stat %s: %v", name, err)
			continue
		}

		if info.IsDir() {
			// Skip symlinks-to-directories at depth 1 (P6).
			if linfo, lerr := os.Lstat(full); lerr == nil && linfo.Mode()&os.ModeSymlink != 0 {
				continue
			}
			pred, ok := allowedSubdirs[name]
			if !ok {
				continue
			}
			subPaths, err := fsutil.WalkSubdir(full, p.baseDir, "claude", pred, skipGlobalSubdir)
			if err != nil {
				log.Printf("claude: discover %s/: %v", name, err)
				continue
			}
			paths = append(paths, subPaths...)
			continue
		}

		if fsutil.IsCredentialFilename(name) || !p.globalAllowlist[name] {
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
		log.Printf("claude: project path does not exist, skipping: %s", proj)
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("stat project dir %s: %w", proj, err)
	}
	if !info.IsDir() {
		log.Printf("claude: project path is not a directory, skipping: %s", proj)
		return nil, nil
	}

	var paths []string
	for _, candidate := range []string{
		filepath.Join(proj, "CLAUDE.md"),
		filepath.Join(proj, ".mcp.json"),
		filepath.Join(proj, ".claude", "settings.json"),
	} {
		if fsutil.FileOrSymlinkToFileExists(candidate) {
			paths = append(paths, candidate)
		}
	}

	claudeDir := filepath.Join(proj, ".claude")
	if fsutil.DirExists(claudeDir) {
		for sub, pred := range projectSubdirs {
			subDir := filepath.Join(claudeDir, sub)
			if !fsutil.DirExists(subDir) {
				continue
			}
			subPaths, werr := fsutil.WalkSubdir(subDir, claudeDir, "claude", pred, nil)
			if werr != nil {
				log.Printf("claude: discover project %s/.claude/%s: %v", proj, sub, werr)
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
			log.Printf("claude: read: skipping %s: %v", abs, err)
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

// Restore writes snapshot files back to disk at their real destinations.
func (p *Provider) Restore(snapshot map[string][]byte) error {
	return p.RestoreTo("", snapshot)
}

// RestoreTo writes snapshot files, re-rooting under root when non-empty.
func (p *Provider) RestoreTo(root string, snapshot map[string][]byte) error {
	for key, data := range snapshot {
		if fsutil.IsCredentialFilename(filepath.Base(key)) {
			log.Printf("claude: restore: skipping credential file %q", key)
			continue
		}
		dest := p.absPath(key)
		if dest == "" {
			log.Printf("claude: restore: skipping unrecognised key %q", key)
			continue
		}
		if !fsutil.IsUnder(dest, p.baseDir) && !fsutil.IsUnderAny(dest, p.projectPaths) {
			log.Printf("claude: restore: rejecting path traversal attempt: %q", key)
			continue
		}
		dest = fsutil.RerootPath(root, dest)
		if err := fsutil.AtomicWrite(dest, data); err != nil {
			return fmt.Errorf("claude: restore %s: %w", key, err)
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
		if !p.globalAllowlist[key] {
			return ""
		}
		return filepath.Join(p.baseDir, key)
	}
	pred, ok := allowedSubdirs[parts[0]]
	if !ok || !pred(key) {
		return ""
	}
	return filepath.Join(p.baseDir, key)
}

func validateProjectKey(key string) string {
	slashed := filepath.ToSlash(filepath.Clean(key))
	base := filepath.Base(slashed)
	if base == "CLAUDE.md" || base == ".mcp.json" {
		return key
	}
	idx := strings.LastIndex(slashed, "/.claude/")
	if idx < 0 {
		return ""
	}
	relUnderClaude := slashed[idx+len("/.claude/"):]
	if relUnderClaude == "settings.json" {
		return key
	}
	parts := strings.SplitN(relUnderClaude, "/", 2)
	if len(parts) != 2 {
		return ""
	}
	pred, ok := projectSubdirs[parts[0]]
	if !ok || !pred(relUnderClaude) {
		return ""
	}
	return key
}
