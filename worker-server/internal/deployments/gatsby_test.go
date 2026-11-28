package deployments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestGatsbyPreparesLockedLegacySharpBeforeCopyingSource(t *testing.T) {
	for _, tc := range []struct {
		name, version, url string
		want               bool
	}{
		{"official native binding", "0.32.6", "https://registry.npmjs.org/sharp/-/sharp-0.32.6.tgz", true},
		{"different registry", "0.32.6", "https://example.invalid/sharp.tgz", false},
		{"newer optional binaries", "0.33.5", "https://registry.npmjs.org/sharp/-/sharp-0.33.5.tgz", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := t.TempDir()
			writeFile(t, app, "package.json", `{"dependencies":{"gatsby":"5"},"scripts":{"build":"gatsby build"}}`)
			writeFile(t, app, "package-lock.json", `{"packages":{"node_modules/sharp":{"version":"`+tc.version+`","resolved":"`+tc.url+`","hasInstallScript":true}}}`)
			if err := writeAppDockerfile(app, app, gatsbyBuilder, pkgManagerNPM); err != nil {
				t.Fatal(err)
			}
			data, err := os.ReadFile(filepath.Join(app, "Dockerfile"))
			if err != nil {
				t.Fatal(err)
			}
			s := string(data)
			pos := strings.Index(s, "--directory=node_modules/sharp")
			if (pos >= 0) != tc.want || tc.want && (pos < strings.Index(s, "npm ci --ignore-scripts") || pos > strings.Index(s, "COPY . .")) {
				t.Fatalf("unexpected native preparation:\n%s", s)
			}
			if tc.want && (!strings.HasPrefix(s, "FROM docker.io/library/node:24-trixie-slim AS builder") || !strings.Contains(s, "node:24-alpine AS runtime")) {
				t.Fatal("the Gatsby build engine requires glibc, not a change to the static runtime")
			}
			if strings.Contains(s, "npm rebuild") || strings.Contains(s, "--ignore-scripts=false") {
				t.Fatal("unrestricted lifecycle scripts enabled")
			}
		})
	}
}
