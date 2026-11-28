package deployments

import (
	"Zero_Devops/worker_server/internal/domain"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
)

func TestStandaloneExternalViteOutputStaysInApp(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "frontend")
	writeFile(t, app, "package.json", `{"scripts":{"build":"tsc -b && vite build"}}`)
	writeFile(t, app, "vite.config.ts", `export default { build: {outDir: '../backend/static'} }`)
	if _, _, ctx, err := prepareApp(root, app, domain.DeployJob{}, zap.NewNop()); err != nil || ctx != app {
		t.Fatalf("expected app-only build context, got %q: %v", ctx, err)
	}
	data, err := os.ReadFile(filepath.Join(app, "Dockerfile"))
	if err != nil || !strings.Contains(string(data), "RUN npm run build -- --outDir dist\n") {
		t.Fatalf("expected generated recipe to override external output: %v\n%s", err, data)
	}
}

func TestWorkspaceExternalViteOutputStaysInApp(t *testing.T) {
	root := t.TempDir()
	app := filepath.Join(root, "frontend")
	writeFile(t, root, "package.json", `{"workspaces":["frontend"]}`)
	writeFile(t, root, "bun.lock", "")
	writeFile(t, app, "package.json", `{"scripts":{"build":"tsc && vite build"}}`)
	writeFile(t, app, "vite.config.ts", `export default { build: {outDir: '../backend/public'} }`)
	if _, _, _, err := prepareApp(root, app, domain.DeployJob{}, zap.NewNop()); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(filepath.Join(app, "Dockerfile"))
	if !strings.Contains(string(data), "RUN bun run build --outDir dist\n") {
		t.Fatal("workspace recipe would compile outside its published directory")
	}
}
