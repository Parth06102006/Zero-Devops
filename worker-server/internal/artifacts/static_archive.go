package artifacts

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"
)

const (
	privateDirectoryMode = 0o700
	privateArchiveMode   = 0o600
)

const (
	maxStaticEntries  = 10000
	maxStaticBytes    = int64(1 << 30)
	maxStaticVersion  = int64(1<<53 - 1)
	staticVersionFile = "version.json"
	staticIndexFile   = "index.html"
)

var staticPathComponent = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)

type staticFile struct {
	name string
	size int64
}

type archiveWriter struct {
	writer io.Writer
	hash   hash.Hash
	bytes  int64
}

func (w *archiveWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > maxStaticBytes-w.bytes {
		return 0, errors.New("static archive exceeds compressed byte limit")
	}
	n, err := io.MultiWriter(w.writer, w.hash).Write(p)
	w.bytes += int64(n)
	return n, err
}

// BuildStaticArchive creates a deterministic gzip tar containing a validated
// static site and a server-assigned version.json, then returns its byte digest.
func BuildStaticArchive(ctx context.Context, siteDir string, buildNumber int64, archivePath string) (string, int64, error) {
	if buildNumber < 1 || buildNumber > maxStaticVersion {
		return "", 0, errors.New("static build number is outside the safe version range")
	}
	root, err := os.Lstat(siteDir)
	if err != nil || !root.IsDir() || root.Mode()&os.ModeSymlink != 0 {
		return "", 0, errors.New("static output must be a regular directory")
	}
	absRoot, err := filepath.Abs(siteDir)
	if err != nil {
		return "", 0, err
	}
	absArchive, err := filepath.Abs(archivePath)
	if err != nil {
		return "", 0, err
	}
	if rel, err := filepath.Rel(absRoot, absArchive); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", 0, errors.New("static archive destination must be outside site output")
	}

	files, err := collectStaticFiles(ctx, siteDir)
	if err != nil {
		return "", 0, err
	}
	files = append(files, staticFile{name: staticVersionFile, size: int64(len(fmt.Sprintf(`{"version":%d}`, buildNumber)))})
	sort.Slice(files, func(i, j int) bool { return files[i].name < files[j].name })

	if err := os.MkdirAll(filepath.Dir(archivePath), privateDirectoryMode); err != nil {
		return "", 0, err
	}
	outputRoot, err := os.OpenRoot(filepath.Dir(archivePath))
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = outputRoot.Close() }()
	archiveName := filepath.Base(archivePath)
	output, err := outputRoot.OpenFile(archiveName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateArchiveMode)
	if err != nil {
		return "", 0, err
	}
	cleanup := true
	defer func() {
		_ = output.Close()
		if cleanup {
			_ = outputRoot.Remove(archiveName)
		}
	}()
	writer := &archiveWriter{writer: output, hash: sha256.New()}
	gzipWriter := gzip.NewWriter(writer)
	gzipWriter.ModTime = time.Unix(0, 0).UTC()
	gzipWriter.OS = 255
	tarWriter := tar.NewWriter(gzipWriter)
	epoch := time.Unix(0, 0).UTC()
	siteRoot, err := os.OpenRoot(siteDir)
	if err != nil {
		return "", 0, err
	}
	defer func() { _ = siteRoot.Close() }()
	if err := writeStaticFiles(ctx, siteRoot, tarWriter, epoch, files, buildNumber); err != nil {
		return "", 0, err
	}
	if err := errors.Join(tarWriter.Close(), gzipWriter.Close()); err != nil {
		return "", 0, err
	}
	if err := finishArchive(output); err != nil {
		return "", 0, err
	}
	cleanup = false
	return hex.EncodeToString(writer.hash.Sum(nil)), writer.bytes, nil
}

func finishArchive(output *os.File) error {
	if err := output.Sync(); err != nil {
		return err
	}
	return output.Close()
}

func writeStaticFiles(ctx context.Context, siteRoot *os.Root, tarWriter *tar.Writer, epoch time.Time, files []staticFile, buildNumber int64) error {
	for _, file := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := tarWriter.WriteHeader(&tar.Header{Name: file.name, Mode: 0o644, Size: file.size, Typeflag: tar.TypeReg, ModTime: epoch,
			Format: tar.FormatPAX}); err != nil {
			return err
		}
		if file.name == staticVersionFile {
			if _, err := fmt.Fprintf(tarWriter, `{"version":%d}`, buildNumber); err != nil {
				return err
			}
			continue
		}
		input, err := siteRoot.Open(file.name)
		if err != nil {
			return err
		}
		info, statErr := input.Stat()
		if statErr == nil && (!info.Mode().IsRegular() || info.Size() != file.size) {
			statErr = errors.New("static output changed while archiving")
		}
		if statErr == nil {
			_, statErr = io.CopyN(tarWriter, input, file.size)
		}
		closeErr := input.Close()
		if err := errors.Join(statErr, closeErr); err != nil {
			return err
		}
	}
	return nil
}

func containsStaticIndex(files []staticFile) bool {
	for _, file := range files {
		if file.name == staticIndexFile {
			return true
		}
	}
	return false
}

func collectStaticFiles(ctx context.Context, siteDir string) ([]staticFile, error) {
	files := make([]staticFile, 0)
	var expanded int64
	err := filepath.WalkDir(siteDir, func(filename string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		info, err := os.Lstat(filename)
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return errors.New("static output cannot contain symlinks")
		}
		if entry.IsDir() {
			return nil
		}
		if !info.Mode().IsRegular() {
			return errors.New("static output cannot contain special files")
		}
		rel, err := filepath.Rel(siteDir, filename)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == staticVersionFile {
			return nil // The server-generated version always wins.
		}
		if err := validateStaticPath(rel); err != nil {
			return err
		}
		expanded += info.Size()
		if expanded > maxStaticBytes || len(files) >= maxStaticEntries-1 {
			return errors.New("static output exceeds configured file or byte limit")
		}
		files = append(files, staticFile{name: rel, size: info.Size()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(files) == 0 {
		return nil, errors.New("static output is empty")
	}
	if !containsStaticIndex(files) {
		return nil, errors.New("static output must contain a regular root index.html")
	}
	return files, nil
}

func validateStaticPath(rel string) error {
	if rel == "." || path.Clean(rel) != rel || strings.HasPrefix(rel, "/") || strings.Contains(rel, "\\") {
		return fmt.Errorf("unsafe static output path %q", rel)
	}
	for _, component := range strings.Split(rel, "/") {
		if !staticPathComponent.MatchString(component) || component == "." || component == ".." {
			return fmt.Errorf("unsafe static output path component %q", component)
		}
	}
	return nil
}
