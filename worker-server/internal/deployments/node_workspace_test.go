package deployments

import (
	"Zero_Devops/worker_server/internal/domain"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
)

func TestNodeWorkspacePreparation(t *testing.T) {
	for _, tt := range []struct {
		name, workspace, lock, manager string
		owned                          bool
	}{
		{"bun", `{"workspaces":["apps/*"]}`, "bun.lock", "bun", true},
		{"pnpm", `{ "devDependencies":{"turbo":"2"}}`, "pnpm-lock.yaml", "pnpm", true},
		{"sibling", `{"workspaces":["other/*"]}`, "bun.lock", "npm", false},
		{"exclude", `{}`, "pnpm-lock.yaml", "npm", false},
		{"standalone", `{"workspaces":["apps/*"]}`, "bun.lock", "npm", false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			root := t.TempDir()
			app := filepath.Join(root, "apps/web")
			writeFile(t, root, "package.json", tt.workspace)
			writeFile(t, root, tt.lock, "")
			if tt.manager == "pnpm" {
				writeFile(t, root, "turbo.json", "{}")
				writeFile(t, root, "pnpm-workspace.yaml", "packages: ['apps/*']\n")
			}
			if tt.name == "exclude" {
				writeFile(t, root, "pnpm-workspace.yaml", "packages: ['apps/*', '!apps/web']\n")
			}
			if tt.name == "standalone" {
				writeFile(t, app, "package-lock.json", "{}")
			}
			writeFile(t, app, "package.json", `{"dependencies":{"vite":"8"},"scripts":{"build":"vite build"}}`)
			_, pm, ctx, err := prepareApp(root, app, domain.DeployJob{WorkingDir: "apps/web"}, zap.NewNop())
			if err != nil {
				t.Fatal(err)
			}
			wantCtx := app
			if tt.owned {
				wantCtx = root
			}
			if pm != tt.manager || ctx != wantCtx {
				t.Fatalf("manager/context = %s %s", pm, ctx)
			}
			data, err := os.ReadFile(filepath.Join(app, "Dockerfile"))
			if err != nil {
				t.Fatal(err)
			}
			text := string(data)
			if tt.owned {
				for _, want := range []string{"--frozen-lockfile --ignore-scripts", "/app/apps/web/dist", "WORKDIR /app/apps/web"} {
					if !strings.Contains(text, want) {
						t.Fatalf("missing %q:\n%s", want, text)
					}
				}
			}
			if tt.manager == "pnpm" && !strings.Contains(text, "turbo run build --filter=./apps/web") {
				t.Fatal(text)
			}
		})
	}
}

func TestNodeManagerRespectsManifestAndLocks(t *testing.T) {
	for _, tc := range []struct {
		manifest string
		locks    []string
		want     string
	}{
		{`{"packageManager":"bun@1.2.14"}`, nil, "bun"}, {`{}`, nil, "npm"}, {`null`, nil, ""}, {`{`, nil, ""}, {`{"packageManager":"bun@1"}`, []string{"pnpm-lock.yaml"}, ""}, {`{}`, []string{"bun.lock", "yarn.lock"}, ""}} {
		t.Run(tc.manifest+strings.Join(tc.locks, "-"), func(t *testing.T) {
			dir := t.TempDir()
			writeFile(t, dir, "package.json", tc.manifest)
			for _, lock := range tc.locks {
				writeFile(t, dir, lock, "")
			}
			pm, _, err := nodeManager(dir)
			if (err != nil) != (tc.want == "") || pm != tc.want {
				t.Fatalf("manager %q err %v", pm, err)
			}
		})
	}
}

func TestSelectedAppNeverBuildsChild(t *testing.T) {
	root := t.TempDir()
	writeFile(t, root, "child/package.json", `{"dependencies":{"express":"4"}}`)
	if _, _, _, e := prepareApp(root, root, domain.DeployJob{WorkingDir: "."}, zap.NewNop()); e == nil {
		t.Fatal("implicitly selected child")
	}
}
