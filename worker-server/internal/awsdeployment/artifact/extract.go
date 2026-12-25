package artifact

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"strings"

	"Zero_Devops/worker_server/internal/awsdeployment/versiondoc"
)

const privateFileMode = 0o600

const privateDirectoryMode = 0o700

// Limits bounds the input archive (including compressed bytes), expanded file
// data, and number of entries. No links, devices or special files are extracted.
type Limits struct {
	ArchiveBytes  int64
	ExpandedBytes int64
	Entries       int
}

const (
	maxBuildEntries         = 10000
	maxVersionDocumentBytes = 4096
	versionFilename         = "version.json"
	indexFilename           = "index.html"
)

func (l Limits) valid() bool {
	return l.ArchiveBytes > 0 && l.ArchiveBytes <= 1<<30 && l.ExpandedBytes > 0 && l.ExpandedBytes <= 1<<30 && l.Entries > 0 && l.Entries <= maxBuildEntries
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}

type boundedReader struct {
	r    io.Reader
	left int64
}

func (r *boundedReader) Read(p []byte) (int, error) {
	if r.left == 0 {
		var extra [1]byte
		n, err := r.r.Read(extra[:])
		if n > 0 {
			return 0, errors.New("artifact: archive input exceeds byte limit")
		}
		return 0, err
	}
	if int64(len(p)) > r.left {
		p = p[:r.left]
	}
	n, err := r.r.Read(p)
	r.left -= int64(n)
	return n, err
}

// Extract creates a fresh private directory under tempRoot. Input is an
// uncompressed tar or gzip-compressed tar, inferred from its magic bytes.
// Everything is deleted on failure. The caller owns cleanup on success.
func Extract(ctx context.Context, input io.Reader, tempRoot string, limits Limits) (directory string, cleanup func() error, err error) {
	if input == nil || !limits.valid() {
		return "", nil, errors.New("artifact: input and positive extraction limits required")
	}
	dir, err := os.MkdirTemp(tempRoot, "static-artifact-")
	if err != nil {
		return "", nil, err
	}
	remove := func() error { return os.RemoveAll(dir) }
	defer func() {
		if err != nil {
			err = errors.Join(err, remove())
		}
	}()
	bounded := &boundedReader{r: contextReader{ctx: ctx, r: input}, left: limits.ArchiveBytes}
	var magic [2]byte
	if _, err = io.ReadFull(bounded, magic[:]); err != nil {
		return "", nil, fmt.Errorf("artifact: read archive header: %w", err)
	}
	var reader = io.MultiReader(strings.NewReader(string(magic[:])), bounded)
	if magic[0] == 0x1f && magic[1] == 0x8b {
		gz, gzipErr := gzip.NewReader(reader)
		if gzipErr != nil {
			return "", nil, fmt.Errorf("artifact: open gzip: %w", gzipErr)
		}
		defer func() { _ = gz.Close() }()
		reader = gz
	}
	// Bound all decoded tar bytes, including padding and extension headers;
	// limiting file sizes alone would not stop a compressed metadata bomb.
	reader = &boundedReader{r: reader, left: limits.ExpandedBytes + int64(limits.Entries)*4096 + (1 << 20)}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return "", nil, err
	}
	defer func() { _ = root.Close() }()
	empty, err := extractTar(ctx, root, tar.NewReader(reader), limits)
	if err != nil {
		return "", nil, err
	}
	// Consume the remainder to verify compressed checksums and byte limits.
	// Padding/trailing bytes are bounded by the input limit (and expanded
	// trailer limit for gzip); they are never treated as another build.
	trailing := io.LimitReader(reader, limits.ArchiveBytes+1)
	n, drainErr := io.Copy(io.Discard, trailing)
	if drainErr != nil {
		return "", nil, fmt.Errorf("artifact: verify archive tail: %w", drainErr)
	}
	if n > limits.ArchiveBytes {
		return "", nil, errors.New("artifact: excessive archive trailing data")
	}
	if empty {
		return "", nil, errors.New("artifact: empty build archive")
	}
	return dir, remove, nil
}

func extractTar(ctx context.Context, root *os.Root, archive *tar.Reader, limits Limits) (empty bool, err error) {
	seen := map[string]bool{}
	filesystemEntries := map[string]bool{}
	var expanded int64
	entries := 0
	for {
		header, nextErr := archive.Next()
		if nextErr == io.EOF {
			break
		}
		if nextErr != nil {
			return false, fmt.Errorf("artifact: read tar header: %w", nextErr)
		}
		entries++
		if entries > limits.Entries {
			return false, errors.New("artifact: too many archive entries")
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		name, err := validatedEntryName(header)
		if err != nil {
			return false, err
		}
		if name == "." {
			continue
		}
		if seen[name] {
			return false, fmt.Errorf("artifact: duplicate archive path %q", name)
		}
		seen[name] = true
		// Count every unique filesystem entry, including implicit ancestors,
		// before MkdirAll. Header-only limits otherwise allow inode amplification.
		for current := name; current != "."; current = path.Dir(current) {
			filesystemEntries[current] = true
			if len(filesystemEntries) > limits.Entries {
				return false, errors.New("artifact: too many filesystem entries")
			}
		}
		if header.Typeflag == tar.TypeDir {
			if header.Size != 0 {
				return false, errors.New("artifact: directory has file data")
			}
			if err := root.MkdirAll(name, privateDirectoryMode); err != nil {
				return false, err
			}
			continue
		}
		if header.Size < 0 || header.Size > limits.ExpandedBytes-expanded {
			return false, errors.New("artifact: expanded archive exceeds byte limit")
		}
		expanded += header.Size
		if err := writeArchiveFile(ctx, root, name, archive, header.Size); err != nil {
			return false, err
		}
	}
	return len(seen) == 0, nil
}

func writeArchiveFile(ctx context.Context, root *os.Root, name string, archive io.Reader, size int64) error {
	if err := root.MkdirAll(path.Dir(name), privateDirectoryMode); err != nil {
		return err
	}
	file, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, privateFileMode)
	if err != nil {
		return err
	}
	_, copyErr := io.CopyN(file, contextReader{ctx: ctx, r: archive}, size)
	return errors.Join(copyErr, file.Close())
}

func validatedEntryName(header *tar.Header) (string, error) {
	if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeDir {
		return "", errors.New("artifact: links and special archive entries are forbidden")
	}
	name := strings.TrimPrefix(header.Name, "./")
	if header.Typeflag == tar.TypeDir {
		name = strings.TrimSuffix(name, "/")
	}
	// The archive root itself is a common tar entry, not a file.
	if (name == "" || name == ".") && header.Typeflag == tar.TypeDir {
		return ".", nil
	}
	if name == "" || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || path.Clean(name) != name || name == ".." ||
		strings.HasPrefix(name, "../") || !fs.ValidPath(name) || len(name) > 1024 {
		return "", fmt.Errorf("artifact: unsafe archive path %q", header.Name)
	}
	for _, part := range strings.Split(name, "/") {
		if !keyComponent.MatchString(part) || part == "." || part == ".." {
			return "", fmt.Errorf("artifact: unsafe archive path component %q", part)
		}
	}
	return name, nil
}

// ValidateBuild requires index.html and a generated {"version":N} document at
// the root. The private immutable build may contain only regular files and
// directories, never symlinks. Version bytes and manifest entry count are bounded.
func ValidateBuild(ctx context.Context, dir string, version int) error {
	if version < 1 {
		return errors.New("artifact: positive build version required")
	}
	root, err := os.Lstat(dir)
	if err != nil || !root.IsDir() || root.Mode()&os.ModeSymlink != 0 {
		return errors.New("artifact: private build directory required")
	}
	entries := 0
	err = filepath.WalkDir(dir, func(_ string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		entries++
		if entries > maxBuildEntries {
			return errors.New("artifact: too many build entries")
		}
		if entry.IsDir() {
			return nil
		}
		if !entry.Type().IsRegular() {
			return errors.New("artifact: build has symlink or special file")
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, name := range []string{indexFilename, versionFilename} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("artifact: build needs regular %s", name)
		}
	}
	buildRoot, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer func() { _ = buildRoot.Close() }()
	file, err := buildRoot.Open(versionFilename)
	if err != nil {
		return err
	}
	defer func() { _ = file.Close() }()
	body, err := io.ReadAll(io.LimitReader(file, maxVersionDocumentBytes+1))
	if err != nil {
		return err
	}
	if len(body) > maxVersionDocumentBytes {
		return errors.New("artifact: version.json too large")
	}
	got, err := versiondoc.Parse(body)
	if err != nil {
		return fmt.Errorf("artifact: invalid version.json: %w", err)
	}
	if got != version {
		return fmt.Errorf("artifact: version.json %d does not match build %d", got, version)
	}
	return nil
}
