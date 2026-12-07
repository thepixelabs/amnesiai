package gemini_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/thepixelabs/amnesiai/pkg/provider/gemini"
)

func TestGemini_AntigravityAnd2026Scopes(t *testing.T) {
	base := t.TempDir()
	proj := t.TempDir()
	write := func(path, body string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	// Gemini CLI 2026 dirs
	write(filepath.Join(base, "skills", "refactor", "SKILL.md"), "# skill")
	write(filepath.Join(base, "hooks", "guard.js"), "// hook")
	write(filepath.Join(base, "policies", "default.toml"), "# policy")
	// Antigravity config/
	write(filepath.Join(base, "config", "config.json"), `{}`)
	write(filepath.Join(base, "config", "mcp_config.json"), `{"mcpServers":{}}`)
	write(filepath.Join(base, "config", "agents", "cto", "agent.md"), "# cto")
	write(filepath.Join(base, "config", "rules", "agent-team.md"), "# team")
	write(filepath.Join(base, "config", "skills", "nano-banana-credentials", "SKILL.md"), "# cred skill")
	write(filepath.Join(base, "config", "plugins", "firebase", "big.js"), "// skip plugins")
	// Antigravity CLI settings.json only (exclude token, brain, db)
	write(filepath.Join(base, "antigravity-cli", "settings.json"), `{"theme":"dark"}`)
	write(filepath.Join(base, "antigravity-cli", "antigravity-oauth-token"), "secret")
	write(filepath.Join(base, "antigravity-cli", "brain", "conv", "log.txt"), "private")
	write(filepath.Join(base, "antigravity-cli", "conversation_summaries.db"), "sqlite")
	// Hidden dir inside extensions/
	write(filepath.Join(base, "extensions", "my-ext", ".git", "config"), "git")
	write(filepath.Join(base, "extensions", "my-ext", "ext.json"), `{}`)
	// Per-project
	write(filepath.Join(proj, "GEMINI.md"), "# project gemini")
	write(filepath.Join(proj, ".gemini", "settings.json"), `{}`)

	p := gemini.NewWithProjects(base, []string{proj})
	snap, err := p.Read()
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	wantPresent := []string{
		filepath.Join("skills", "refactor", "SKILL.md"),
		filepath.Join("hooks", "guard.js"),
		filepath.Join("policies", "default.toml"),
		filepath.Join("config", "config.json"),
		filepath.Join("config", "mcp_config.json"),
		filepath.Join("config", "agents", "cto", "agent.md"),
		filepath.Join("config", "rules", "agent-team.md"),
		filepath.Join("config", "skills", "nano-banana-credentials", "SKILL.md"),
		filepath.Join("antigravity-cli", "settings.json"),
		filepath.Join("extensions", "my-ext", "ext.json"),
		filepath.Join(proj, "GEMINI.md"),
		filepath.Join(proj, ".gemini", "settings.json"),
	}
	for _, k := range wantPresent {
		if _, ok := snap[k]; !ok {
			t.Errorf("expected %q to be backed up", k)
		}
	}

	wantAbsent := []string{
		filepath.Join("config", "plugins", "firebase", "big.js"),
		filepath.Join("antigravity-cli", "antigravity-oauth-token"),
		filepath.Join("antigravity-cli", "brain", "conv", "log.txt"),
		filepath.Join("antigravity-cli", "conversation_summaries.db"),
		filepath.Join("extensions", "my-ext", ".git", "config"),
	}
	for _, k := range wantAbsent {
		if _, ok := snap[k]; ok {
			t.Errorf("expected %q to be excluded", k)
		}
	}

	// Round-trip restore to fresh base dir
	dest := t.TempDir()
	projDest := t.TempDir()
	rp := gemini.NewWithProjects(dest, []string{projDest})
	globalOnly := map[string][]byte{}
	for k, v := range snap {
		if !filepath.IsAbs(k) {
			globalOnly[k] = v
		}
	}
	if err := rp.Restore(globalOnly); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	for k := range globalOnly {
		if _, err := os.Stat(filepath.Join(dest, k)); err != nil {
			t.Errorf("Restore did not write %s: %v", k, err)
		}
	}
}
