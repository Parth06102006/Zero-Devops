package deployments

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"Zero_Devops/worker_server/internal/domain"

	"go.uber.org/zap"
)

func TestManifestlessStaticSiteCopiesOnlyPublicAssets(t *testing.T) {
	app := t.TempDir()
	for _, f := range []string{"index.html", "js/site.js", "style/site.css", ".env.local-test", ".git/config", ".github/workflows/build.yml", "README.md", staticReadme, "photos/Clear.jpg", "pictures/portrait.jpg", "favicon/favicon.ico", "meta/.private.png", "audio/effect.wav", "sounds/music.ogg", "icon.cur", "robots.txt", "sitemap.xml", netlifyConfig, "images/design.psd", "help/diagram.gif", "license.txt", "ReadMe.txt", "js/site.js.map", "images/banner (2).png", staticLicence, "styles/_base.scss", "styles/_theme.sass"} {
		writeFile(t, app, f, "fixture")
	}
	b, _, ctx, err := prepareApp(app, app, domain.DeployJob{}, zap.NewNop())
	if err != nil {
		t.Fatal(err)
	}
	if b != htmlBuilder || ctx != app {
		t.Fatalf("wrong recipe/context: %s %s", b.Name, ctx)
	}
	data, err := os.ReadFile(filepath.Join(app, "Dockerfile"))
	if err != nil {
		t.Fatal(err)
	}
	text := string(data)
	for _, need := range []string{`"index.html"`, `"js/site.js"`, `"style/site.css"`, `"photos/Clear.jpg"`, `"pictures/portrait.jpg"`, `"favicon/favicon.ico"`, `"audio/effect.wav"`, `"sounds/music.ogg"`, `"icon.cur"`, `"robots.txt"`, `"sitemap.xml"`, `"help/diagram.gif"`, `"images/banner (2).png"`} {
		if !strings.Contains(text, need) {
			t.Fatalf("public asset not packaged: %s", need)
		}
	}
	for _, bad := range []string{"COPY .", `"."`, ".env.local-test", ".git", staticReadme, ".private.png", netlifyConfig, "design.psd", "license.txt", "ReadMe.txt", "site.js.map", staticLicence, "_base.scss", "_theme.sass"} {
		if strings.Contains(text, bad) {
			t.Fatalf("published private or unrelated file: %s", bad)
		}
	}
}

func TestHTMLRejectsSymlinkedAssets(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "index.html", "hello")
	writeFile(t, app, "cursor.cur", "not copied through a symlink")
	if err := os.Symlink(filepath.Join(app, "cursor.cur"), filepath.Join(app, "alias.cur")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := prepareApp(app, app, domain.DeployJob{}, zap.NewNop()); err == nil {
		t.Fatal("symlinked asset accepted")
	}
}

func TestHTMLDoesNotPublishMixedOrAmbiguousProject(t *testing.T) {
	for _, path := range []string{"WEB-INF/web.xml", "backend/service.js", "package.json", "js/private.pem", "photos/server.php", "pictures/server.php", "favicon/private.pem", "audio/server.php", "sounds/private.pem", "private/robots.txt", "js/sitemap.xml", "_headers", "private.map", "styles/_data.json", "styles/_trick.scss/index.html", "*.js", "archive.zip", "data.bin"} {
		t.Run(path, func(t *testing.T) {
			app := t.TempDir()
			writeFile(t, app, "index.html", "hello")
			writeFile(t, app, path, "{}")
			b, _, _, err := prepareApp(app, app, domain.DeployJob{}, zap.NewNop())
			if err == nil && b == htmlBuilder {
				t.Fatal("non-static application accepted")
			}
		})
	}
}
