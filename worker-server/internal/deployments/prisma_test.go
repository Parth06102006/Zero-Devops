package deployments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPrismaClassicGeneratesOnlyBuiltinClient(t *testing.T) {
	for _, tc := range []struct {
		name, schema, path string
		want               bool
	}{
		{"classic client", "generator client {\n provider = \"prisma-client-js\"\n previewFeatures = []\n}\n", "src/prisma/schema.prisma", true},
		{"custom generator", "generator client {\n provider = \"my-generator\"\n}\n", "src/prisma/schema.prisma", false},
		{"commented generator", "/*\ngenerator client {\nprovider = \"prisma-client-js\"\n}\n*/", "src/prisma/schema.prisma", false},
		{"custom output", "generator client {\nprovider = \"prisma-client-js\"\noutput = \"./generated\"\n}\n", "src/prisma/schema.prisma", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app := t.TempDir()
			writeFile(t, app, "package.json", `{"scripts":{"build":"nx build","start":"nx serve"},"dependencies":{"@prisma/client":"4.16.2"},"devDependencies":{"prisma":"4.16.2"},"prisma":{"schema":"src/prisma/schema.prisma"}}`)
			writeFile(t, app, "package-lock.json", "{}")
			writeFile(t, app, tc.path, tc.schema)
			if err := writeAppDockerfile(app, app, nodeBuilder, pkgManagerNPM); err != nil {
				t.Fatal(err)
			}
			b, err := os.ReadFile(filepath.Join(app, "Dockerfile"))
			if err != nil {
				t.Fatal(err)
			}
			recipe := string(b)
			pos := strings.Index(recipe, "./node_modules/.bin/prisma generate --generator client --schema src/prisma/schema.prisma")
			if (pos >= 0) != tc.want || tc.want && (pos > strings.Index(recipe, "RUN npm run build") || !strings.Contains(recipe, "COPY --from=builder /app/node_modules/.prisma/client ./node_modules/.prisma/client")) {
				t.Fatalf("unexpected Prisma preparation:\n%s", recipe)
			}
			if strings.Contains(recipe, "migrate") || !strings.Contains(recipe, "--ignore-scripts") {
				t.Fatal("generation must not migrate or enable lifecycle scripts")
			}
		})
	}
}
