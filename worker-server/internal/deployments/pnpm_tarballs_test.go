package deployments

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPNPMTarballsInstallInputs(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "pnpm-lock.yaml", "lockfileVersion: '9.0'")
	writeFile(t, app, "package.json", `{"packageManager":"pnpm@9.15.0","dependencies":{"next":"15"}}`)
	baseline := nextRecipeForTarballs(t, app)
	writeFile(t, app, "package.json", `{
		"packageManager":"pnpm@9.15.0",
		"dependencies":{"next":"15","prod":"file:packages/archive.tgz"},
		"optionalDependencies":{"opts":"file:packed/opts.tar.gz"},
		"devDependencies":{"dev":"file:./tools/packed/tool.tgz"}
	}`)
	const prod = `COPY ["packages/archive.tgz","./packages/archive.tgz"]` + "\n"
	const optional = `COPY ["packed/opts.tar.gz","./packed/opts.tar.gz"]` + "\n"
	const dev = `COPY ["tools/packed/tool.tgz","./tools/packed/tool.tgz"]` + "\n"
	for _, name := range []string{"packages/archive.tgz", "packed/opts.tar.gz", "tools/packed/tool.tgz", "packages/undeclared.tgz"} {
		writeFile(t, app, name, "archive fixture")
	}
	want := strings.Replace(baseline, "RUN "+pmInstallCommands[pkgManagerPNPM], prod+optional+dev+"RUN "+pmInstallCommands[pkgManagerPNPM], 1)
	want = strings.Replace(want, "RUN "+pmProductionInstallCommands[pkgManagerPNPM], prod+optional+"RUN "+pmProductionInstallCommands[pkgManagerPNPM], 1)
	got := nextRecipeForTarballs(t, app)
	if got != want {
		t.Fatalf("archive COPYs must be the only changes and precede the relevant install\n%s", got)
	}
}

func TestPNPMTarballsRejectUnsafeInputs(t *testing.T) {
	for _, tc := range []struct{ name, path string }{
		{"missing", "missing.tgz"},
		{"absolute", "/outside.tgz"},
		{"outside", "../outside.tgz"},
		{"parent segment", "dir/../file.tgz"},
		{"directory", "dir.tgz"},
		{"glob", "*.tgz"},
		{"copy variable", "$ARCHIVE.tgz"},
		{"leaf symlink", "link.tgz"},
		{"directory symlink", "alias/file.tgz"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := t.TempDir()
			manifest, err := json.Marshal(map[string]any{
				"packageManager": "pnpm@9.15.0", "dependencies": map[string]string{"local": "file:" + tc.path},
			})
			if err != nil {
				t.Fatal(err)
			}
			writeFile(t, app, "package.json", string(manifest))
			writeFile(t, app, "pnpm-lock.yaml", "lockfileVersion: '9.0'")
			writeFile(t, app, "file.tgz", "fixture")
			writeFile(t, app, "dir/file.tgz", "fixture")
			writeFile(t, app, "dir.tgz/contents", "fixture")
			for link, target := range map[string]string{"link.tgz": "file.tgz", "alias": "dir"} {
				if err := os.Symlink(target, filepath.Join(app, link)); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeAppDockerfile(app, app, nextjsBuilder, pkgManagerPNPM); err == nil || !strings.Contains(err.Error(), "pnpm local tarball") {
				t.Fatalf("expected a path validation error, got %v", err)
			}
		})
	}
}

func nextRecipeForTarballs(t *testing.T, app string) string {
	t.Helper()
	if err := writeAppDockerfile(app, app, nextjsBuilder, pkgManagerPNPM); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(app, templateDockerfile))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}
