package deployments

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

type fakeBuildahCommand struct {
	mountPath string
	calls     [][]string
}

func (f *fakeBuildahCommand) Output(_ context.Context, args ...string) (string, error) {
	f.calls = append(f.calls, append([]string(nil), args...))
	switch args[0] {
	case "from":
		return "ctr-1", nil
	case "mount":
		return f.mountPath, nil
	default:
		return "", nil
	}
}
func (f *fakeBuildahCommand) Run(_ context.Context, args ...string) error {
	f.calls = append(f.calls, append([]string(nil), args...))
	return nil
}

func TestExtractStaticSiteCopiesOnlyRegularFilesAndCleansBuildahContainer(t *testing.T) {
	root := t.TempDir()
	static := filepath.Join(root, htmlImageRoot)
	if err := os.MkdirAll(filepath.Join(static, "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(static, "index.html"), []byte("site"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(static, "assets", "app.js"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	command := &fakeBuildahCommand{mountPath: root}
	dest := filepath.Join(t.TempDir(), "export")
	if err := extractStaticSiteWithRunner(context.Background(), "deploy-abc:latest", htmlImageRoot, dest, command); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "assets", "app.js")); err != nil || string(got) != "ok" {
		t.Fatalf("copied asset = %q, %v", got, err)
	}
	if !reflect.DeepEqual(command.calls, [][]string{{"from", "--quiet", "deploy-abc:latest"}, {"mount", "ctr-1"}, {"unmount", "ctr-1"}, {"rm", "ctr-1"}}) {
		t.Fatalf("Buildah calls = %#v", command.calls)
	}
}

func TestExtractStaticSiteRejectsSymlinksAndStillCleansContainer(t *testing.T) {
	root := t.TempDir()
	static := filepath.Join(root, htmlImageRoot)
	if err := os.MkdirAll(static, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("/etc/passwd", filepath.Join(static, "index.html")); err != nil {
		t.Fatal(err)
	}
	command := &fakeBuildahCommand{mountPath: root}
	if err := extractStaticSiteWithRunner(context.Background(), "deploy-abc:latest", htmlImageRoot, filepath.Join(t.TempDir(), "export"), command); err == nil {
		t.Fatal("static extraction accepted a symlink")
	}
	if len(command.calls) != 4 || command.calls[2][0] != "unmount" || command.calls[3][0] != "rm" {
		t.Fatalf("Buildah resource cleanup calls = %#v", command.calls)
	}
}

func TestViteStaticExportUsesRecipeOutput(t *testing.T) {
	app := t.TempDir()
	const config = "export default { build: { outDir: 'custom/site' } }"
	if err := os.WriteFile(filepath.Join(app, "vite.config.js"), []byte(config), 0o600); err != nil {
		t.Fatal(err)
	}
	output, err := staticImageRoot(app, viteBuilder)
	if err != nil || output != "app/custom/site" {
		t.Fatalf("static output = %q, %v", output, err)
	}
	root := t.TempDir()
	site := filepath.Join(root, output)
	if err := os.MkdirAll(site, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "index.html"), []byte("vite fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(t.TempDir(), "site")
	command := &fakeBuildahCommand{mountPath: root}
	if err := extractStaticSiteWithRunner(t.Context(), "deploy-abc:latest", output, dest, command); err != nil {
		t.Fatal(err)
	}
	if got, err := os.ReadFile(filepath.Join(dest, "index.html")); err != nil || string(got) != "vite fixture" {
		t.Fatalf("exported fixture = %q, %v", got, err)
	}
}
