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

// Limits bounds the input archive (including compressed bytes), expanded file
// data, and number of entries. No links, devices or special files are extracted.
type Limits struct {
	ArchiveBytes  int64
	ExpandedBytes int64
	Entries       int
}

func (l Limits) valid() bool {
	return l.ArchiveBytes > 0 && l.ArchiveBytes <= 1<<30 && l.ExpandedBytes > 0 && l.ExpandedBytes <= 1<<30 && l.Entries > 0 && l.Entries <= 10000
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
	var reader io.Reader = io.MultiReader(strings.NewReader(string(magic[:])), bounded)
	if magic[0] == 0x1f && magic[1] == 0x8b {
		gz, gzipErr := gzip.NewReader(reader)
		if gzipErr != nil {
			return "", nil, fmt.Errorf("artifact: open gzip: %w", gzipErr)
		}
		defer gz.Close()
		reader = gz
	}
	// Bound all decoded tar bytes, including padding and extension headers;
	// limiting file sizes alone would not stop a compressed metadata bomb.
	reader = &boundedReader{r: reader, left: limits.ExpandedBytes + int64(limits.Entries)*4096 + (1 << 20)}
	archive := tar.NewReader(reader)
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
			return "", nil, fmt.Errorf("artifact: read tar header: %w", nextErr)
		}
		entries++
		if entries > limits.Entries {
			return "", nil, errors.New("artifact: too many archive entries")
		}
		if err = ctx.Err(); err != nil {
			return "", nil, err
		}
		if header.Typeflag != tar.TypeReg && header.Typeflag != tar.TypeDir {
			return "", nil, errors.New("artifact: links and special archive entries are forbidden")
		}
		name := header.Name
		if strings.HasPrefix(name, "./") {
			name = strings.TrimPrefix(name, "./")
		}
		if header.Typeflag == tar.TypeDir {
			name = strings.TrimSuffix(name, "/")
		}
		// The archive root itself is a common tar entry, not a file.
		if (name == "" || name == ".") && header.Typeflag == tar.TypeDir {
			continue
		}
		if name == "" || strings.Contains(name, "\\") || strings.HasPrefix(name, "/") || path.Clean(name) != name || name == ".." || strings.HasPrefix(name, "../") || !fs.ValidPath(name) || len(name) > 1024 {
			return "", nil, fmt.Errorf("artifact: unsafe archive path %q", header.Name)
		}
		for _, part := range strings.Split(name, "/") {
			if !keyComponent.MatchString(part) || part == "." || part == ".." {
				return "", nil, fmt.Errorf("artifact: unsafe archive path component %q", part)
			}
		}
		if seen[name] {
			return "", nil, fmt.Errorf("artifact: duplicate archive path %q", name)
		}
		seen[name] = true
		// Count every unique filesystem entry, including implicit ancestors,
		// before MkdirAll. Header-only limits otherwise allow inode amplification.
		for current := name; current != "."; current = path.Dir(current) {
			filesystemEntries[current] = true
			if len(filesystemEntries) > limits.Entries {
				return "", nil, errors.New("artifact: too many filesystem entries")
			}
		}
		dest := filepath.Join(dir, filepath.FromSlash(name))
		if header.Typeflag == tar.TypeDir {
			if header.Size != 0 {
				return "", nil, errors.New("artifact: directory has file data")
			}
			if err = os.MkdirAll(dest, 0700); err != nil {
				return "", nil, err
			}
			continue
		}
		if header.Size < 0 || header.Size > limits.ExpandedBytes-expanded {
			return "", nil, errors.New("artifact: expanded archive exceeds byte limit")
		}
		expanded += header.Size
		if err = os.MkdirAll(filepath.Dir(dest), 0700); err != nil {
			return "", nil, err
		}
		file, openErr := os.OpenFile(dest, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
		if openErr != nil {
			return "", nil, openErr
		}
		_, err = io.CopyN(file, contextReader{ctx: ctx, r: archive}, header.Size)
		closeErr := file.Close()
		if err = errors.Join(err, closeErr); err != nil {
			return "", nil, err
		}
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
	if len(seen) == 0 {
		return "", nil, errors.New("artifact: empty build archive")
	}
	return dir, remove, nil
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
	err = filepath.WalkDir(dir, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		entries++
		if entries > 10000 {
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
	for _, name := range []string{"index.html", "version.json"} {
		info, err := os.Lstat(filepath.Join(dir, name))
		if err != nil || !info.Mode().IsRegular() {
			return fmt.Errorf("artifact: build needs regular %s", name)
		}
	}
	file, err := os.Open(filepath.Join(dir, "version.json"))
	if err != nil {
		return err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, 4097))
	if err != nil {
		return err
	}
	if len(body) > 4096 {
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
