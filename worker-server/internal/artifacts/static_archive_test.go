package artifacts

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestBuildStaticArchiveIsDeterministicAndWritesAuthoritativeVersion(t *testing.T) {
	site := t.TempDir()
	if err := os.MkdirAll(filepath.Join(site, "assets"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "index.html"), []byte("<h1>site</h1>"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "assets", "app.js"), []byte("ok()"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "version.json"), []byte(`{"version":1}`), 0o600); err != nil {
		t.Fatal(err)
	}
	first, second := filepath.Join(t.TempDir(), "first.tar.gz"), filepath.Join(t.TempDir(), "second.tar.gz")
	firstDigest, _, err := BuildStaticArchive(context.Background(), site, 8, first)
	if err != nil {
		t.Fatal(err)
	}
	secondDigest, _, err := BuildStaticArchive(context.Background(), site, 8, second)
	if err != nil {
		t.Fatal(err)
	}
	if firstDigest != secondDigest {
		t.Fatalf("archive digests differ: %s != %s", firstDigest, secondDigest)
	}
	body, err := os.ReadFile(first)
	if err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256(body)
	if firstDigest != hex.EncodeToString(hash[:]) {
		t.Fatalf("digest %s does not identify exact archive bytes", firstDigest)
	}
	gz, err := gzip.NewReader(filepathReader(t, first))
	if err != nil {
		t.Fatal(err)
	}
	archive := tar.NewReader(gz)
	files := map[string]string{}
	for {
		header, err := archive.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		data, err := io.ReadAll(archive)
		if err != nil {
			t.Fatal(err)
		}
		files[header.Name] = string(data)
	}
	if files["index.html"] != "<h1>site</h1>" || files["assets/app.js"] != "ok()" || files["version.json"] != `{"version":8}` {
		t.Fatalf("archive contents = %#v", files)
	}
}

func filepathReader(t *testing.T, path string) io.Reader {
	t.Helper()
	file, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = file.Close() })
	return file
}

func TestBuildStaticArchiveRejectsMissingIndexSymlinksAndInvalidVersion(t *testing.T) {
	site := t.TempDir()
	if err := os.WriteFile(filepath.Join(site, "other.html"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	out := filepath.Join(t.TempDir(), "site.tar.gz")
	if _, _, err := BuildStaticArchive(context.Background(), site, 1, out); err == nil {
		t.Fatal("archive accepted output without root index.html")
	}
	if _, _, err := BuildStaticArchive(context.Background(), site, 0, out); err == nil {
		t.Fatal("archive accepted a non-positive build number")
	}
	if err := os.Symlink("other.html", filepath.Join(site, "index.html")); err != nil {
		t.Fatal(err)
	}
	if _, _, err := BuildStaticArchive(context.Background(), site, 1, out); err == nil {
		t.Fatal("archive accepted a symlinked index.html")
	}
}

func TestBuildStaticArchiveRejectsUnsafeArchiveNames(t *testing.T) {
	site := t.TempDir()
	if err := os.WriteFile(filepath.Join(site, "index.html"), []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(site, "unsafe name.js"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, _, err := BuildStaticArchive(context.Background(), site, 1, filepath.Join(t.TempDir(), "site.tar.gz")); err == nil {
		t.Fatal("archive accepted a filename rejected by the deployment extractor")
	}
}
