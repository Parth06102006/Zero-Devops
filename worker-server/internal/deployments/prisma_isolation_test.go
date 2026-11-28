package deployments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrismaMetadataDoesNotChangeUnrelatedNodeResolution(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "package.json", `{"dependencies":{"express":"5"},"prisma":false}`)
	if _, err := detectFramework(app); err != nil {
		t.Fatal(err)
	}
}

func TestPrismaSchemaCannotEscapeApp(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "package.json", `{"scripts":{"build":"tsc"},"dependencies":{"prisma":"4","@prisma/client":"4"},"prisma":{"schema":"../outside.prisma"}}`)
	writeFile(t, app, "package-lock.json", "{}")
	if err := writeAppDockerfile(app, app, nodeBuilder, pkgManagerNPM); err == nil {
		t.Fatal("escaping schema accepted")
	}
}

func TestExplicitNxCommandDoesNotRequireInferredArtifact(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "project.json", `{"projectType":"application","sourceRoot":"src","targets":{"build":{"executor":"@nx/esbuild:esbuild","options":{"main":"src/main.ts","platform":"node","outputPath":"dist/api","format":["cjs"]}},"serve":{"executor":"@nx/js:node"}}}`)
	writeFile(t, app, "package.json", `{"scripts":{"start":"nx serve","build":"nx build"},"devDependencies":{"nx":"17"}}`)
	writeFile(t, app, "zero-devops.build.json", `{"runtime_command":["node","dist/custom.js"]}`)
	writeFile(t, app, "package-lock.json", "{}")
	if err := writeAppDockerfile(app, app, nodeBuilder, pkgManagerNPM); err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(filepath.Join(app, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(b), "test -f dist/api/main.js") || !strings.Contains(string(b), `"dist/custom.js"`) {
		t.Fatal("inferred artifact interfered with explicit runtime")
	}
}
