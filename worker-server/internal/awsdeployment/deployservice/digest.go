// Package deployservice orchestrates static and dynamic releases.
package deployservice

import (
	"fmt"
	"io"
	"os"
	"path/filepath"

	"Zero_Devops/worker_server/internal/awsdeployment/digest"
	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

// ReadDigest reads a local digest file. It is a local/testing compatibility
// mode only: the supported dynamic contract is the image_digest request field,
// supplied by CI after its own push. ReadDigest never pushes an image.
func ReadDigest(path string) (string, error) {
	// Digest files should be tiny. Reject special files before opening (a FIFO
	// could block a request indefinitely), and bound reads even if the file grows.
	info, err := os.Stat(path)
	if err != nil {
		return "", fmt.Errorf("%w: %s: %v", domain.ErrInvalidDigestPath, path, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%w: %s must be a regular file", domain.ErrInvalidDigestPath, path)
	}
	const maxDigestBytes = 4 << 10
	if info.Size() > maxDigestBytes {
		return "", fmt.Errorf("%w: %s exceeds %d bytes", domain.ErrInvalidDigest, path, maxDigestBytes)
	}
	root, err := os.OpenRoot(filepath.Dir(path))
	if err != nil {
		return "", fmt.Errorf("%w: %s: %v", domain.ErrInvalidDigestPath, path, err)
	}
	defer func() { _ = root.Close() }()
	file, err := root.Open(filepath.Base(path))
	if err != nil {
		return "", fmt.Errorf("%w: %s: %v", domain.ErrInvalidDigestPath, path, err)
	}
	defer func() { _ = file.Close() }()
	b, err := io.ReadAll(io.LimitReader(file, maxDigestBytes+1))
	if err != nil {
		return "", fmt.Errorf("%w: %s: %v", domain.ErrInvalidDigestPath, path, err)
	}
	if len(b) > maxDigestBytes {
		return "", fmt.Errorf("%w: %s exceeds %d bytes", domain.ErrInvalidDigest, path, maxDigestBytes)
	}
	d, err := digest.Normalize(string(b))
	if err != nil {
		return "", fmt.Errorf("%w: %s does not contain a valid sha256 digest: %v", domain.ErrInvalidDigest, path, err)
	}
	return d, nil
}
