// Package agents implements the amnesiai Provider for the shared Agent Skills
// standard directory (~/.agents/ or $AGENTS_HOME).
//
// Backed-up subdirectories under ~/.agents/:
//   - skills/**  cross-agent skill packs (SKILL.md, references/, scripts/, assets/)
//
// Per-project directories (for each path in ProjectPaths):
//   - <project>/.agents/skills/**
//
// Excludes hidden/junk directories (.git, .trash, __pycache__, node_modules),
// junk files (*.pyc, *.sqlite*, .DS_Store), and credential-named files.
package agents

import (
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	"github.com/thepixelabs/amnesiai/internal/provider"
	"github.com/thepixelabs/amnesiai/internal/provider/fsutil"
)

var defaultTopLevelFiles = map[string]bool{}

var allowedTopLevelDirs = map[string]func(rel string) bool{
	"skills": fsutil.NotHidden,
}

func resolveBaseDir() (string, error) {
	if v := os.Getenv("AGENTS_HOME"); v != "" {
		return fsutil.ExpandHome(v), nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("agents: cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".agents"), nil
}

var _ provider.Provider = (*Provider)(nil)

// Provider implements provider.Provider for ~/.agents/ shared skills.
type Provider struct {
	baseDir       string
	projectPaths  []string
	topLevelFiles map[string]bool
}

func init() {
	provider.RegisterFactory("agents", func(o provider.ProviderOpts) (provider.Provider, error) {
		baseDir, err := resolveBaseDir()
		if err != nil {
			return nil, err
		}
		return &Provider{
			baseDir:       baseDir,
			projectPaths:  o.ProjectPaths,
			topLevelFiles: fsutil.ApplyOverride(defaultTopLevelFiles, o.Overrides["agents"]),
		}, nil
	})
}

// New returns a new Agents Provider targeting $AGENTS_HOME or ~/.agents/.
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

func (p *Provider) Name() string    { return "agents" }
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
			log.Printf("agents: discover project %s: %v", proj, err)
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
		return nil, fmt.Errorf("agents: stat base dir: %w", err)
	}

	var paths []string
	entries, err := os.ReadDir(p.baseDir)
	if err != nil {
		return nil, fmt.Errorf("agents: read base dir: %w", err)
	}
	for _, e := range entries {
		name := e.Name()
		full := filepath.Join(p.baseDir, name)
		info, err := os.Stat(full)
		if err != nil {
			log.Printf("agents: discover: stat %s: %v", name, err)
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
			subPaths, werr := fsutil.WalkSubdir(full, p.baseDir, "agents", pred, nil)
			if werr != nil {
				log.Printf("agents: discover %s/: %v", name, werr)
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
	agentsDir := filepath.Join(proj, ".agents")
	skillsDir := filepath.Join(agentsDir, "skills")
	if !fsutil.DirExists(skillsDir) {
		return nil, nil
	}
	return fsutil.WalkSubdir(skillsDir, agentsDir, "agents", fsutil.NotHidden, nil)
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
			log.Printf("agents: read: skipping %s: %v", abs, err)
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
			log.Printf("agents: restore: skipping excluded file %s", key)
			continue
		}
		dest := p.absPath(key)
		if dest == "" {
			log.Printf("agents: restore: skipping non-allowlisted path %s", key)
			continue
		}
		if !fsutil.IsUnder(dest, p.baseDir) && !fsutil.IsUnderAny(dest, p.projectPaths) {
			log.Printf("agents: restore: rejecting path traversal attempt: %s", key)
			continue
		}
		dest = fsutil.RerootPath(root, dest)
		if err := fsutil.AtomicWrite(dest, data); err != nil {
			return fmt.Errorf("agents: restore %s: %w", key, err)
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
		slashed := filepath.ToSlash(filepath.Clean(key))
		idx := strings.LastIndex(slashed, "/.agents/skills/")
		if idx < 0 {
			return ""
		}
		rel := slashed[idx+len("/.agents/"):]
		if !fsutil.NotHidden(rel) {
			return ""
		}
		return key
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
