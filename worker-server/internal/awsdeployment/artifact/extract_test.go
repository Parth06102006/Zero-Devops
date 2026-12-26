package artifact

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type entry struct {
	name, body string
	kind       byte
}

func archiveBytes(t *testing.T, entries []entry, compressed bool) []byte {
	t.Helper()
	var out bytes.Buffer
	w := tar.NewWriter(&out)
	for _, e := range entries {
		kind := e.kind
		if kind == 0 {
			kind = tar.TypeReg
		}
		size := int64(len(e.body))
		if kind != tar.TypeReg {
			size = 0
		}
		h := &tar.Header{Name: e.name, Typeflag: kind, Size: size, Mode: 0600}
		if kind == tar.TypeSymlink || kind == tar.TypeLink {
			h.Linkname = "../../escape"
		}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if size > 0 {
			if _, err := w.Write([]byte(e.body)); err != nil {
				t.Fatal(err)
			}
		}
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	if !compressed {
		return out.Bytes()
	}
	var zipped bytes.Buffer
	gz := gzip.NewWriter(&zipped)
	if _, err := gz.Write(out.Bytes()); err != nil {
		t.Fatal(err)
	}
	if err := gz.Close(); err != nil {
		t.Fatal(err)
	}
	return zipped.Bytes()
}
func limits() Limits { return Limits{ArchiveBytes: 1 << 20, ExpandedBytes: 1 << 20, Entries: 100} }
func TestExtractAndValidateBuild(t *testing.T) {
	for _, compressed := range []bool{false, true} {
		body := archiveBytes(t, []entry{{"./", "", tar.TypeDir}, {"./index.html", "hello", 0}, {"version.json", `{"version":42}`, 0}, {"assets/app.js", "hello", 0}}, compressed)
		dir, cleanup, err := Extract(context.Background(), bytes.NewReader(body), t.TempDir(), limits())
		if err != nil {
			t.Fatal(err)
		}
		if err := ValidateBuild(context.Background(), dir, 42); err != nil {
			t.Fatal(err)
		}
		if err := cleanup(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Fatal("private copy not removed")
		}
	}
}
func TestUnsafeArchiveRejectedAndCleaned(t *testing.T) {
	for _, entries := range [][]entry{
		{{"../escape", "bad", 0}}, {{"/escape", "bad", 0}}, {{"a/../../escape", "bad", 0}}, {{"a\\escape", "bad", 0}}, {{"link", "", tar.TypeSymlink}}, {{"link", "", tar.TypeLink}}, {{"fifo", "", tar.TypeFifo}}, {{"same", "1", 0}, {"same", "2", 0}}, {{"parent", "1", 0}, {"parent/child", "2", 0}},
	} {
		root := t.TempDir()
		body := archiveBytes(t, entries, false)
		if dir, _, err := Extract(context.Background(), bytes.NewReader(body), root, limits()); err == nil || dir != "" {
			t.Fatalf("accepted %+v", entries)
		}
		files, err := os.ReadDir(root)
		if err != nil || len(files) != 0 {
			t.Fatalf("failed extraction leaked files: %v %v", files, err)
		}
	}
}
func TestExtractionLimitsChecksumAndCancellation(t *testing.T) {
	body := archiveBytes(t, []entry{{"index.html", strings.Repeat("a", 100), 0}, {"version.json", `{"version":1}`, 0}}, false)
	for _, limit := range []Limits{{ArchiveBytes: 10, ExpandedBytes: 1000, Entries: 10}, {ArchiveBytes: 10000, ExpandedBytes: 10, Entries: 10}, {ArchiveBytes: 10000, ExpandedBytes: 1000, Entries: 1}} {
		if _, _, err := Extract(context.Background(), bytes.NewReader(body), t.TempDir(), limit); err == nil {
			t.Fatalf("accepted limits %+v", limit)
		}
	}
	zipped := archiveBytes(t, []entry{{"index.html", "x", 0}}, true)
	zipped[len(zipped)-5] ^= 0xff
	if _, _, err := Extract(context.Background(), bytes.NewReader(zipped), t.TempDir(), limits()); err == nil {
		t.Fatal("accepted broken gzip checksum")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, _, err := Extract(ctx, bytes.NewReader(body), t.TempDir(), limits()); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation: %v", err)
	}
}
func TestBuildVersionAndLinks(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "index.html"), []byte("x"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{`{"version":2}`, `null`, `{"version":1,"extra":2}`, `{"version":1} {}`, `{"version":"1"}`, `{"version":1,"version":null}`, `{"Version":1}`, `{"version":null}`, `{"version":1.0}`} {
		if err := os.WriteFile(filepath.Join(dir, "version.json"), []byte(version), 0600); err != nil {
			t.Fatal(err)
		}
		if err := ValidateBuild(context.Background(), dir, 1); err == nil {
			t.Fatalf("accepted %s", version)
		}
	}
	if err := os.WriteFile(filepath.Join(dir, "version.json"), []byte(`{"version":1}`), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("index.html", filepath.Join(dir, "link")); err != nil {
		t.Fatal(err)
	}
	if err := ValidateBuild(context.Background(), dir, 1); err == nil {
		t.Fatal("accepted linked build")
	}
}
func TestImplicitDirectoriesCountTowardExtractionBudget(t *testing.T) {
	root := t.TempDir()
	body := archiveBytes(t, []entry{{"a/b/c/d/file", "", 0}}, false)
	limit := limits()
	limit.Entries = 4
	if _, _, err := Extract(context.Background(), bytes.NewReader(body), root, limit); err == nil {
		t.Fatal("implicit directories bypassed entry budget")
	}
	files, err := os.ReadDir(root)
	if err != nil || len(files) != 0 {
		t.Fatalf("leaked extraction %v %v", files, err)
	}
	// A later explicit header for an implicit directory is not another inode.
	body = archiveBytes(t, []entry{{"a/file", "", 0}, {"a/", "", tar.TypeDir}}, false)
	limit.Entries = 2
	_, cleanup, err := Extract(context.Background(), bytes.NewReader(body), root, limit)
	if err != nil {
		t.Fatal(err)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
}

func TestArtifactKeys(t *testing.T) {
	if err := ValidateProjectKey("artifacts", "my-app", "artifacts/my-app/build-42.tar.gz"); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"../x.tar", "/x.tar", "a/../x.tar", "a\\x.tar", "s3://bucket/x.tar", "a/%2e%2e/x.tar", "artifacts/other/42.tar", "artifacts/my-app/42.zip", "artifacts/my-app/..tar/../x.tar"} {
		if err := ValidateProjectKey("artifacts", "my-app", key); err == nil {
			t.Fatalf("accepted %q", key)
		}
	}
}
