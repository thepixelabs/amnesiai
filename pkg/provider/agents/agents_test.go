package agents_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/thepixelabs/amnesiai/pkg/provider/agents"
)

func TestAgents_DiscoverAndRestoreRoundTrip(t *testing.T) {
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

	write(filepath.Join(base, "skills", "aws-auth", "SKILL.md"), "# aws-auth")
	write(filepath.Join(base, "skills", "aws-auth", "references", "tokens.md"), "# docs")
	write(filepath.Join(base, "skills", ".trash", "old", "SKILL.md"), "# trashed")
	write(filepath.Join(base, "skills", "aws-auth", "oauth_creds.json"), `{"secret":"no"}`)
	write(filepath.Join(proj, ".agents", "skills", "local-skill", "SKILL.md"), "# local")

	p := agents.NewWithProjects(base, []string{proj})
	snap, err := p.Read()
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	wantPresent := []string{
		filepath.Join("skills", "aws-auth", "SKILL.md"),
		filepath.Join("skills", "aws-auth", "references", "tokens.md"),
		filepath.Join(proj, ".agents", "skills", "local-skill", "SKILL.md"),
	}
	for _, k := range wantPresent {
		if _, ok := snap[k]; !ok {
			t.Errorf("expected %q in agents snapshot", k)
		}
	}
	if _, ok := snap[filepath.Join("skills", ".trash", "old", "SKILL.md")]; ok {
		t.Error("expected .trash skill to be excluded")
	}
	if _, ok := snap[filepath.Join("skills", "aws-auth", "oauth_creds.json")]; ok {
		t.Error("expected oauth_creds.json to be excluded")
	}

	dest := t.TempDir()
	rp := agents.NewWithBaseDir(dest)
	globalSnap := map[string][]byte{
		filepath.Join("skills", "aws-auth", "SKILL.md"): []byte("# restored"),
		filepath.Join("skills", ".trash", "bad.md"):     []byte("skip"),
	}
	if err := rp.Restore(globalSnap); err != nil {
		t.Fatalf("Restore: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "skills", "aws-auth", "SKILL.md")); err != nil {
		t.Errorf("expected restored SKILL.md: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dest, "skills", ".trash", "bad.md")); err == nil {
		t.Error("expected .trash file not to be restored")
	}
}
