package workspace_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/anYuJia/agentbridge/internal/workspace"
)

func TestValidatorRestrictsWorkspace(t *testing.T) {
	root := t.TempDir()
	child := filepath.Join(root, "project")
	if err := os.Mkdir(child, 0o755); err != nil {
		t.Fatal(err)
	}
	v, err := workspace.NewValidator(true, []string{root})
	if err != nil {
		t.Fatal(err)
	}
	got, err := v.Validate(child)
	if err != nil {
		t.Fatalf("child rejected: %v", err)
	}
	want, err := filepath.EvalSymlinks(child)
	if err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("workspace = %q, want %q", got, want)
	}
	if _, err := v.Validate(filepath.Dir(root)); err == nil {
		t.Fatal("parent workspace was accepted")
	}
}
