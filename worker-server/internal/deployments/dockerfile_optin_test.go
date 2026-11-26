package deployments

import (
	"os"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestValidateSelectedDockerfileRequiresTrackedRegularRootFile(t *testing.T) {
	root := t.TempDir()
	if out, err := exec.Command("git", "-C", root, "init", "-q").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v %s", err, out)
	}
	app := filepath.Join(root, "apps", "web")
	if err := os.MkdirAll(app, 0o755); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(app, "Dockerfile")
	if err := os.WriteFile(path, []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", root, "add", "apps/web/Dockerfile").Run(); err != nil {
		t.Fatal(err)
	}
	if err := validateSelectedDockerfile(root, app); err != nil {
		t.Fatalf("valid tracked Dockerfile rejected: %v", err)
	}

	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", path); err != nil {
		t.Fatal(err)
	}
	if err := validateSelectedDockerfile(root, app); err == nil {
		t.Fatal("symlink Dockerfile accepted")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := exec.Command("git", "-C", root, "reset", "-q", "--", "apps/web/Dockerfile").Run(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("FROM scratch\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := validateSelectedDockerfile(root, app); err == nil {
		t.Fatal("untracked Dockerfile accepted")
	}
	if err := validateSelectedDockerfile(root, filepath.Join(root, "..", "outside")); err == nil {
		t.Fatal("escaping selected app accepted")
	}
}
