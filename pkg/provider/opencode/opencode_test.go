package opencode_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/thepixelabs/amnesiai/pkg/provider/opencode"
)

func TestOpenCode_DiscoverAndRestoreRoundTrip(t *testing.T) {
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

	write(filepath.Join(base, "opencode.json"), `{}`)
	write(filepath.Join(base, "opencode.jsonc"), `// comments`)
	write(filepath.Join(base, "AGENTS.md"), "# agents")
	write(filepath.Join(base, "tui.json"), `{}`)
	write(filepath.Join(base, "agents", "reviewer.md"), "# reviewer")
	write(filepath.Join(base, "commands", "deploy.md"), "# deploy")
	write(filepath.Join(base, "skills", "custom", "SKILL.md"), "# skill")
	// Exclusions
	write(filepath.Join(base, "opencode.jsonc.bak"), "old")
	write(filepath.Join(base, "opencode.json.yours-backup"), "old")
	write(filepath.Join(base, "agents-backup-2026-07-09", "old.md"), "old")
	write(filepath.Join(base, "node_modules", "pkg", "index.js"), "npm")
	write(filepath.Join(base, "package-lock.json"), "{}")
	write(filepath.Join(base, "auth.json"), `{"token":"x"}`)
	// Project
	write(filepath.Join(proj, "opencode.jsonc"), `{}`)
	write(filepath.Join(proj, ".opencode", "agents", "local.md"), "# local")

	p := opencode.NewWithProjects(base, []string{proj})
	snap, err := p.Read()
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	wantPresent := []string{
		"opencode.json",
		"opencode.jsonc",
		"AGENTS.md",
		"tui.json",
		filepath.Join("agents", "reviewer.md"),
		filepath.Join("commands", "deploy.md"),
		filepath.Join("skills", "custom", "SKILL.md"),
		filepath.Join(proj, "opencode.jsonc"),
		filepath.Join(proj, ".opencode", "agents", "local.md"),
	}
	for _, k := range wantPresent {
		if _, ok := snap[k]; !ok {
			t.Errorf("expected %q in opencode snapshot", k)
		}
	}

	wantAbsent := []string{
		"opencode.jsonc.bak",
		"opencode.json.yours-backup",
		filepath.Join("agents-backup-2026-07-09", "old.md"),
		filepath.Join("node_modules", "pkg", "index.js"),
		"package-lock.json",
		"auth.json",
	}
	for _, k := range wantAbsent {
		if _, ok := snap[k]; ok {
			t.Errorf("expected %q to be excluded", k)
		}
	}

	// Restore global snapshot into fresh dir
	dest := t.TempDir()
	rp := opencode.NewWithBaseDir(dest)
	globalSnap := map[string][]byte{
		"opencode.jsonc":                []byte(`{"ok":true}`),
		filepath.Join("agents", "a.md"): []byte("# a"),
		"auth.json":                     []byte(`{"no":true}`),
	}
	if err := rp.Restore(globalSnap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "opencode.jsonc")); err != nil {
		t.Errorf("expected opencode.jsonc to be restored: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "auth.json")); err == nil {
		t.Error("expected auth.json not to be restored")
	}
}
