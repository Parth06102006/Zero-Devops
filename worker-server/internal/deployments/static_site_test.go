package deployments

import (
	"Zero_Devops/worker_server/internal/domain"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.uber.org/zap"
)

func TestManifestlessStaticSiteTracesReferences(t *testing.T) {
	app := t.TempDir()
	files := map[string]string{
		"index.html":              `<a href="pages/about.html?x=1#top">About</a><img src="images/a.png"><link rel="stylesheet" href="assets/theme/site.css"><a href="download/files/manual.pdf">PDF</a><script src="scripts/data.json"></script>`,
		"pages/about.html":        `<img src="../images/b.png"><a href="/missing-route">route</a><a href="/missing-directory/">directory route</a>`,
		"assets/theme/site.css":   `@import "nested.css"; .x{background:url(../../images/bg.png)}`,
		"assets/theme/nested.css": `.y{background:url("../../images/another.png")}`,
		"images/a.png":            "a", "images/b.png": "b", "images/bg.png": "bg", "images/another.png": "x", "download/files/manual.pdf": "pdf", "scripts/data.json": "{}",
		"archive.zip": "unrelated", bowerManifest: "{}", "notes.txt": "unrelated", ".secret": "secret",
	}
	for p, v := range files {
		writeFile(t, app, p, v)
	}
	if err := os.Symlink(filepath.Join(app, "archive.zip"), filepath.Join(app, "unrelated-link")); err != nil {
		t.Fatal(err)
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
	for _, need := range []string{`"index.html"`, `"pages/about.html"`, `"assets/theme/site.css"`, `"assets/theme/nested.css"`, `"download/files/manual.pdf"`, `"scripts/data.json"`, `"images/another.png"`, `"images/bg.png"`, `"images/b.png"`, `"images/a.png"`} {
		if !strings.Contains(text, need) {
			t.Errorf("referenced file missing: %s", need)
		}
	}
	for _, bad := range []string{"archive.zip", bowerManifest, "notes.txt", ".secret", "unrelated-link"} {
		if strings.Contains(text, bad) {
			t.Errorf("unreferenced file included: %s", bad)
		}
	}
	if strings.Contains(text, "COPY .") || strings.Contains(text, "*") {
		t.Fatal("unsafe broad COPY")
	}
}

func TestHTMLRejectsUnsafeReferences(t *testing.T) {
	for _, tc := range []struct {
		name, reference string
		symlink         bool
	}{{"secret", "../.env", false}, {"backend", "server.php", false}, {"traversal", "../../outside.png", false}, {"symlink", "alias.png", true}, {"glob", "*.png", false}} {
		t.Run(tc.name, func(t *testing.T) {
			app := t.TempDir()
			writeFile(t, app, "index.html", `<img src="`+tc.reference+`">`)
			writeFile(t, app, "server.php", "<?php")
			writeFile(t, app, "real.png", "x")
			if tc.symlink {
				if err := os.Symlink(filepath.Join(app, "real.png"), filepath.Join(app, "alias.png")); err != nil {
					t.Fatal(err)
				}
			}
			if _, _, _, err := prepareApp(app, app, domain.DeployJob{}, zap.NewNop()); err == nil {
				t.Fatal("unsafe reference accepted")
			}
		})
	}
}

func TestHTMLRejectsReferencedPrivateFiles(t *testing.T) {
	for _, name := range []string{"private.pem", "keys/server.key", "database.sql", "backup.zip", "package.json", bowerManifest, "credentials.json", "secrets.json", "credentials/export.json"} {
		t.Run(name, func(t *testing.T) {
			app := t.TempDir()
			writeFile(t, app, "index.html", `<a href="`+name+`">Download</a>`)
			writeFile(t, app, name, "not public")
			if _, err := renderHTMLSite(app, "__PUBLIC_FILES__"); err == nil {
				t.Fatal("private file accepted for publication")
			}
		})
	}
}

func TestHTMLRejectsUnsupportedBaseURL(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "index.html", `<base href="/cdn/"><a href="config.json">Config</a>`)
	writeFile(t, app, "config.json", "{}")
	if _, err := renderHTMLSite(app, "__PUBLIC_FILES__"); err == nil {
		t.Fatal("ignored base href and published a different file")
	}
}

func TestHTMLBoundsReferenceCount(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "index.html", strings.Repeat(`<img src="image.png">`, 32769))
	writeFile(t, app, "image.png", "image")
	if _, err := renderHTMLSite(app, "__PUBLIC_FILES__"); err == nil {
		t.Fatal("accepted too many references")
	}
}

func TestStaticTracesInlineCSSAndDirectoryLinks(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "index.html", `<style>.hero{background:url(hero.png)}</style><p style="background:url(bg.png)"></p><a href="/docs">Docs</a>`)
	for _, f := range []string{"hero.png", "bg.png", "docs/index.html"} {
		writeFile(t, app, f, "asset")
	}
	recipe, err := renderHTMLSite(app, "__PUBLIC_FILES__")
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{"hero.png", "bg.png", "docs/index.html"} {
		if !strings.Contains(recipe, `"`+f+`"`) {
			t.Errorf("referenced file missing: %s", f)
		}
	}
}

func TestStaticUsesWebRootAndToleratesMissingIcons(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "index.html", `<link href="../favicon.ico" rel="shortcut ICON"><img src="../images/hero.png">`)
	writeFile(t, app, "images/hero.png", "image")
	recipe, err := renderHTMLSite(app, "__PUBLIC_FILES__")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(recipe, `"images/hero.png"`) || strings.Contains(recipe, "favicon.ico") {
		t.Fatalf("unexpected publication: %s", recipe)
	}
}

func TestStaticStillRequiresStylesheetsAndRejectsUnsafeIcons(t *testing.T) {
	for _, markup := range []string{`<link rel="stylesheet" href="missing.css">`, `<link rel="icon" href="../icon.png">`} {
		root := t.TempDir()
		app := filepath.Join(root, "site")
		writeFile(t, app, "index.html", markup)
		writeFile(t, root, "outside.png", "outside")
		if err := os.Symlink(filepath.Join(root, "outside.png"), filepath.Join(app, "icon.png")); err != nil {
			t.Fatal(err)
		}
		if _, err := renderHTMLSite(app, "__PUBLIC_FILES__"); err == nil {
			t.Fatalf("accepted unsafe or missing required reference: %s", markup)
		}
	}
}

func TestUnreferencedSymlinkIsIgnored(t *testing.T) {
	app := t.TempDir()
	writeFile(t, app, "index.html", "<p>ok</p>")
	writeFile(t, app, "secret", "x")
	if err := os.Symlink(filepath.Join(app, "secret"), filepath.Join(app, "unrelated")); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := prepareApp(app, app, domain.DeployJob{}, zap.NewNop()); err != nil {
		t.Fatal(err)
	}
}
