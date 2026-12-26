// Package artifact validates artifact identities and safely materializes static
// tarballs. It has no AWS dependency; the S3 source uses these helpers.
package artifact

import (
	"fmt"
	"path"
	"regexp"
	"strings"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/routing"
)

var keyComponent = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._-]*$`)
var archiveIdentity = regexp.MustCompile(`^sha256-([a-f0-9]{64})\.tar(?:\.gz)?$`)

// ContentDigest validates the immutable AWS source contract without IO.
func ContentDigest(prefix, project, key string) (string, error) {
	if err := ValidateProjectKey(prefix, project, key); err != nil {
		return "", err
	}
	match := archiveIdentity.FindStringSubmatch(path.Base(key))
	if match == nil {
		return "", fmt.Errorf("%w: artifact filename must contain its archive SHA-256", domain.ErrInvalidInput)
	}
	return match[1], nil
}

// ValidateKey checks a relative slash-separated key, not a URL. Names are
// deliberately portable and free of traversal, control characters and escapes.
func ValidateKey(key string) error {
	if key == "" || len(key) > 1024 || path.Clean(key) != key || strings.HasPrefix(key, "/") || strings.Contains(key, "\\") {
		return fmt.Errorf("%w: invalid artifact key", domain.ErrInvalidInput)
	}
	for _, part := range strings.Split(key, "/") {
		if part == "." || part == ".." || !keyComponent.MatchString(part) {
			return fmt.Errorf("%w: unsafe artifact key component", domain.ErrInvalidInput)
		}
	}
	if !strings.HasSuffix(key, ".tar.gz") && !strings.HasSuffix(key, ".tar") {
		return fmt.Errorf("%w: artifact must be a .tar or .tar.gz build", domain.ErrInvalidInput)
	}
	return nil
}

// ValidateProjectKey restricts the key to <configured-prefix>/<project>/... .
func ValidateProjectKey(prefix, project, key string) error {
	if err := routing.ValidateProject(project); err != nil {
		return err
	}
	if prefix == "" || path.Clean(prefix) != prefix || strings.HasPrefix(prefix, "/") {
		return fmt.Errorf("%w: invalid artifact prefix", domain.ErrInvalidInput)
	}
	for _, part := range strings.Split(prefix, "/") {
		if part == "." || part == ".." || !keyComponent.MatchString(part) {
			return fmt.Errorf("%w: invalid artifact prefix", domain.ErrInvalidInput)
		}
	}
	if err := ValidateKey(key); err != nil {
		return err
	}
	if !strings.HasPrefix(key, prefix+"/"+project+"/") {
		return fmt.Errorf("%w: artifact key is outside project namespace", domain.ErrInvalidInput)
	}
	return nil
}
