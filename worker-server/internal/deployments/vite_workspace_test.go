package deployments

import (
	"Zero_Devops/worker_server/internal/domain"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
)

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
