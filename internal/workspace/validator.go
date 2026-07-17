package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// Validator canonicalizes workspaces and restricts them to configured roots.
type Validator struct {
	workspaceOnly bool
	roots         []string
}

func NewValidator(workspaceOnly bool, roots []string) (*Validator, error) {
	v := &Validator{workspaceOnly: workspaceOnly}
	for _, root := range roots {
		canonical, err := canonicalDir(root)
		if err != nil {
			return nil, fmt.Errorf("invalid allowed root %q: %w", root, err)
		}
		v.roots = append(v.roots, canonical)
	}
	return v, nil
}

func (v *Validator) Validate(path string) (string, error) {
	if path == "" {
		var err error
		path, err = os.Getwd()
		if err != nil {
			return "", fmt.Errorf("get current workspace: %w", err)
		}
	}
	canonical, err := canonicalDir(path)
	if err != nil {
		return "", fmt.Errorf("invalid workspace %q: %w", path, err)
	}
	if !v.workspaceOnly {
		return canonical, nil
	}
	for _, root := range v.roots {
		if within(root, canonical) {
			return canonical, nil
		}
	}
	return "", fmt.Errorf("workspace %q is outside allowed roots", canonical)
}

func canonicalDir(path string) (string, error) {
	abs, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	resolved, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory")
	}
	return filepath.Clean(resolved), nil
}

func within(root, candidate string) bool {
	rel, err := filepath.Rel(root, candidate)
	if err != nil {
		return false
	}
	return rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel))
}
