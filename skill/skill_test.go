package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseAndFormat(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "deploy")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, "SKILL.md")
	body := "---\nname: deploy\ndescription: Ship the service.\n---\n\nRun the deploy script.\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}

	s, err := Parse(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.Name != "deploy" {
		t.Fatalf("Name = %q, want %q", s.Name, "deploy")
	}
	if got := FormatForPrompt([]*Skill{s}); !strings.Contains(got, "<name>deploy</name>") {
		t.Fatalf("FormatForPrompt() = %q, want the skill in the catalog", got)
	}
}
