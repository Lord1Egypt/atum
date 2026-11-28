package research

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The imported strategy library is reference material only: no first-party
// code may load or execute it, and it stays out of the container build
// context (R06).
func TestStrategyLibraryIsNeverExecuted(t *testing.T) {
	root := filepath.Join("..", "..")
	ignore, err := os.ReadFile(filepath.Join(root, ".dockerignore"))
	if err != nil || !strings.Contains(string(ignore), "strategy-library/") {
		t.Fatalf(".dockerignore must exclude strategy-library/: %v", err)
	}
	self, _ := filepath.Abs("library_guard_test.go")
	err = filepath.WalkDir(root, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			switch d.Name() {
			case "strategy-library", "node_modules", ".git", "docs", "dist":
				return filepath.SkipDir
			}
			return nil
		}
		ext := filepath.Ext(p)
		if ext != ".go" && ext != ".ts" && ext != ".tsx" && ext != ".js" && ext != ".mjs" && ext != ".sh" && ext != ".yaml" && ext != ".yml" {
			return nil
		}
		if abs, _ := filepath.Abs(p); abs == self {
			return nil
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		for i, line := range strings.Split(string(data), "\n") {
			// Exclusions (for example a scanner's --skip-dirs) are allowed.
			if strings.Contains(line, "strategy-library") && !strings.Contains(line, "--skip-dirs") {
				t.Errorf("%s:%d references strategy-library", p, i+1)
			}
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
}
