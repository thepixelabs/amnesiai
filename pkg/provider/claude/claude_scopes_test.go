package claude_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/thepixelabs/amnesiai/pkg/provider/claude"
)

func TestClaude_2026ScopesAndExclusions(t *testing.T) {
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

	// New global scopes
	write(filepath.Join(base, "hooks", "verify.py"), "print('ok')\n")
	write(filepath.Join(base, "hooks", "__pycache__", "verify.cpython-314.pyc"), "bytecode")
	write(filepath.Join(base, "rules", "security.md"), "# rules")
	write(filepath.Join(base, "agent-memory", "cto", "MEMORY.md"), "# mem")
	write(filepath.Join(base, "agent-memory", "article-writer", "author-voice.md"), "# voice")
	write(filepath.Join(base, "skills", "my-skill", "SKILL.md"), "# skill")
	// Exclusions
	write(filepath.Join(base, "skills", ".trash", "123", "old", "SKILL.md"), "# trashed")
	write(filepath.Join(base, "skills", "synced", "bucket-uuid", "pdf", "SKILL.md"), "# synced")
	write(filepath.Join(base, "skills", "my-skill", "oauth_token.json"), `{"tok":"x"}`)
	write(filepath.Join(base, ".oauth-token"), "secret")

	// New project scopes
	write(filepath.Join(proj, ".mcp.json"), `{"mcpServers":{}}`)
	write(filepath.Join(proj, ".claude", "rules", "testing.md"), "# test rules")
	write(filepath.Join(proj, ".claude", "hooks", "lint.sh"), "#!/bin/sh\n")
	write(filepath.Join(proj, ".claude", "settings.local.json"), `{"local":true}`)

	p := claude.NewWithProjects(base, []string{proj})
	snap, err := p.Read()
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	wantPresent := []string{
		filepath.Join("hooks", "verify.py"),
		filepath.Join("rules", "security.md"),
		filepath.Join("agent-memory", "cto", "MEMORY.md"),
		filepath.Join("agent-memory", "article-writer", "author-voice.md"),
		filepath.Join("skills", "my-skill", "SKILL.md"),
		filepath.Join(proj, ".mcp.json"),
		filepath.Join(proj, ".claude", "rules", "testing.md"),
		filepath.Join(proj, ".claude", "hooks", "lint.sh"),
	}
	for _, k := range wantPresent {
		if _, ok := snap[k]; !ok {
			t.Errorf("expected %q to be backed up", k)
		}
	}

	wantAbsent := []string{
		filepath.Join("hooks", "__pycache__", "verify.cpython-314.pyc"),
		filepath.Join("skills", ".trash", "123", "old", "SKILL.md"),
		filepath.Join("skills", "synced", "bucket-uuid", "pdf", "SKILL.md"),
		filepath.Join("skills", "my-skill", "oauth_token.json"),
		".oauth-token",
		filepath.Join(proj, ".claude", "settings.local.json"),
	}
	for _, k := range wantAbsent {
		if _, ok := snap[k]; ok {
			t.Errorf("expected %q to be excluded", k)
		}
	}
}
