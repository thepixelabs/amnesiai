package fsutil_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/thepixelabs/amnesiai/internal/provider/fsutil"
)

func TestIsCredentialFilename(t *testing.T) {
	shouldBlock := []string{
		"oauth_creds.json",
		"auth.json",
		"auth_token.key",
		"credentials.json",
		".credentials.json",
		".oauth-token",
		"antigravity-oauth-token",
		"secret_store.json",
		"api_key.json",
		"server.pem",
		"client.p12",
		"private.key",
		"github_token",
	}
	for _, name := range shouldBlock {
		if !fsutil.IsCredentialFilename(name) {
			t.Errorf("IsCredentialFilename(%q) = false, want true", name)
		}
	}

	shouldAllow := []string{
		"settings.json",
		"keybindings.json",
		"mcp_config.json",
		"permissions-config.json",
		"author-voice-and-conventions.md",
		"technique_juce_token_first_reskin.md",
		"credentials.md",
		"managed-login-oauth.md",
		"verify-before-stop.py",
	}
	for _, name := range shouldAllow {
		if fsutil.IsCredentialFilename(name) {
			t.Errorf("IsCredentialFilename(%q) = true, want false", name)
		}
	}
}

func TestWalkSubdir_SkipsHiddenDirsAndPycache(t *testing.T) {
	base := t.TempDir()
	skills := filepath.Join(base, "skills")

	write := func(rel, body string) {
		full := filepath.Join(base, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(full, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}

	write("skills/my-skill/SKILL.md", "# skill")
	write("skills/.trash/old/SKILL.md", "# trashed")
	write("skills/synced/bucket/SKILL.md", "# synced")
	write("skills/my-skill/__pycache__/mod.pyc", "bytecode")
	write("skills/my-skill/auth.json", `{"token":"x"}`)
	write("skills/my-skill/.DS_Store", "mac")

	got, err := fsutil.WalkSubdir(skills, base, "test", fsutil.NotHidden, func(rel string) bool {
		return filepath.ToSlash(rel) == "skills/synced"
	})
	if err != nil {
		t.Fatalf("WalkSubdir: %v", err)
	}
	if len(got) != 1 {
		t.Fatalf("WalkSubdir returned %d paths, want 1: %v", len(got), got)
	}
	want := filepath.Join(base, "skills", "my-skill", "SKILL.md")
	if got[0] != want {
		t.Errorf("got[0] = %q, want %q", got[0], want)
	}
}
