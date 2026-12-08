package deployments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNxServeRuntimeUsesCompiledServer(t *testing.T) {
	for _, tc := range []struct{ name, executor, override, start, want string }{
		{"declared cjs server", nxEsbuild, "{}", nxServe, "dist/api/main.js"},
		{"production override", nxEsbuild, `{"outputPath":"dist/prod"}`, nxServe, "dist/prod/main.js"},
		{"other executor", "different:executor", "{}", nxServe, `"npm", "start"`},
		{"custom launch", nxEsbuild, "{}", "node bootstrap.js", `"npm", "start"`},
		{"escape ignored", nxEsbuild, `{"outputPath":"dist/../../wrong"}`, nxServe, `"npm", "start"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := t.TempDir()
			writeFile(t, app, "package.json", `{"scripts":{"build":"nx build","start":"`+tc.start+`"},"devDependencies":{"nx":"17"}}`)
			writeFile(t, app, "package-lock.json", "{}")
			writeFile(t, app, "project.json", `{"projectType":"application","sourceRoot":"src","targets":{"build":{"executor":"`+tc.executor+`","defaultConfiguration":"production","options":{"main":"src/main.ts","platform":"node","outputPath":"dist/api","format":["cjs"]},"configurations":{"production":`+tc.override+`}},"serve":{"executor":"@nx/js:node"}}}`)
			if err := writeAppDockerfile(app, app, nodeBuilder, pkgManagerNPM); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(app, "Dockerfile"))
			if err != nil {
				t.Fatal(err)
			}
			_, cmd, _ := strings.Cut(string(data), "\nCMD ")
			if !strings.Contains(cmd, tc.want) {
				t.Fatalf("expected %s, got %s", tc.want, cmd)
			}
		})
	}
}
