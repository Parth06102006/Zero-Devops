package deployments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWidenedContextPreservesExclusions(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "apps/site")
	writeFile(t, root, ".dockerignore", ".root-secret\n")
	writeFile(t, app, ".dockerignore", ".app-secret\n")
	if err := os.Symlink("missing", filepath.Join(root, "dangling")); err != nil {
		t.Fatal(err)
	}
	rules, err := workspaceIgnore(root, app)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{".root-secret", "apps/site/.app-secret", ".git", "dangling"} {
		if !strings.Contains(rules, want+"\n") {
			t.Fatalf("missing exclusion %s: %s", want, rules)
		}
	}
	if err := os.Symlink(t.TempDir(), filepath.Join(root, "outside")); err != nil {
		t.Fatal(err)
	}
	if _, err := workspaceIgnore(root, app); err == nil {
		t.Fatal("escaping context accepted")
	}
}
func TestReactRouterServerRecipe(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "package.json", `{"dependencies":{"@react-router/serve":"8","vite":"8"},"scripts":{"start":"react-router-serve ./build/server/index.js"}}`)
	writeFile(t, app, "vite.config.ts", "")
	b, err := detectFramework(app)
	if err != nil || b.DefaultOutputDir != "" || b.Template != remixBuilder.Template {
		t.Fatalf("server artifact treated as static: %v %v", b, err)
	}
}
