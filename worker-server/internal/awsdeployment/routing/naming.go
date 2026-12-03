// Package routing contains pure, standard-library host-routing primitives for
// the shared ALB. It deliberately does not import an AWS SDK: the next phase
// adapts these functions to listener rules and target groups.
package routing

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"strings"
)

var (
	// ErrInvalidProject means a project cannot safely be used in a hostname or
	// target-group name.
	ErrInvalidProject = errors.New("invalid project for routing")
	// ErrInvalidHostNamespace means the configured base domain is not a usable
	// DNS namespace.
	ErrInvalidHostNamespace = errors.New("invalid host namespace")
	// ErrInvalidHostname means a hostname is not a legal DNS name.
	ErrInvalidHostname = errors.New("invalid hostname")
	// ErrTargetGroupConflict means an existing target-group name is not the
	// deterministic name owned by this project. Callers must fail closed and
	// must not mutate the other resource.
	ErrTargetGroupConflict = errors.New("target group name conflict")
	// ErrHostConflict means an existing host rule belongs to a different
	// project or does not match the deterministic hostname.
	ErrHostConflict = errors.New("host rule conflict")
)

var (
	// A project is the leading DNS label of <project>.<base-domain>, so it must
	// start and end with an alphanumeric character. This is stricter than an
	// arbitrary lowercase slug: a trailing hyphen cannot be a DNS label.
	projectRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,37}[a-z0-9]$`)
	prefixRe    = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,6}[a-z0-9])?$`)
	labelRe     = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
	namespaceRe = regexp.MustCompile(`^[a-z][a-z0-9]*(?:-[a-z0-9]+)*$`)
)

const (
	// MaxTargetGroupNameLength is the AWS ALB target-group name limit.
	MaxTargetGroupNameLength = 32
	// MaxDNSNameLength is the DNS name length limit.
	MaxDNSNameLength = 253
	// maxDNSLabelLength is the DNS label length limit.
	maxDNSLabelLength = 63
)

// ValidateProject checks the project namespace shared with request validation:
// 2-39 lowercase characters from a-z, 0-9, and '-', starting and ending with an
// alphanumeric. The trailing character must be alphanumeric because the project
// is also the leading DNS label in host-based routing.
func ValidateProject(project string) error {
	if !projectRe.MatchString(project) {
		return fmt.Errorf("%w: %q must be 2-39 chars of a-z, 0-9, '-'", ErrInvalidProject, project)
	}
	return nil
}

// ValidateHostNamespace checks the configured base domain. It must be a
// lowercase DNS name with at least two labels, no scheme, port, path, wildcard,
// or trailing dot. A wildcard certificate and hosted zone are separate
// infrastructure prerequisites and are not invented here.
func ValidateHostNamespace(baseDomain string) error {
	if baseDomain == "" {
		return fmt.Errorf("%w: base domain is empty", ErrInvalidHostNamespace)
	}
	if baseDomain != strings.TrimSpace(baseDomain) {
		return fmt.Errorf("%w: %q has surrounding whitespace", ErrInvalidHostNamespace, baseDomain)
	}
	if strings.HasSuffix(baseDomain, ".") {
		return fmt.Errorf("%w: %q must not have a trailing dot", ErrInvalidHostNamespace, baseDomain)
	}
	if len(baseDomain) > MaxDNSNameLength {
		return fmt.Errorf("%w: %q exceeds %d characters", ErrInvalidHostNamespace, baseDomain, MaxDNSNameLength)
	}
	labels := strings.Split(baseDomain, ".")
	if len(labels) < 2 {
		return fmt.Errorf("%w: %q needs at least two labels", ErrInvalidHostNamespace, baseDomain)
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > maxDNSLabelLength || !labelRe.MatchString(label) {
			return fmt.Errorf("%w: %q has an invalid label %q", ErrInvalidHostNamespace, baseDomain, label)
		}
	}
	return nil
}

// ValidateHostname checks a complete lowercase DNS hostname.
func ValidateHostname(host string) error {
	if host == "" || len(host) > MaxDNSNameLength || host != strings.TrimSpace(host) {
		return fmt.Errorf("%w: %q", ErrInvalidHostname, host)
	}
	labels := strings.Split(host, ".")
	if len(labels) < 2 {
		return fmt.Errorf("%w: %q needs at least two labels", ErrInvalidHostname, host)
	}
	for _, label := range labels {
		if len(label) == 0 || len(label) > maxDNSLabelLength || !labelRe.MatchString(label) {
			return fmt.Errorf("%w: %q has an invalid label %q", ErrInvalidHostname, host, label)
		}
	}
	return nil
}

// ValidNamespace is the shared Terraform/runtime resource namespace contract.
// Names are 1-40 lowercase characters, letter-leading with single separators.
func ValidNamespace(name string) bool {
	return len(name) <= 40 && namespaceRe.MatchString(name)
}

// ValidateALBHostname checks the stricter ALB host-header contract, not just DNS.
func ValidateALBHostname(host string) error {
	if err := ValidateHostname(host); err != nil {
		return err
	}
	last := host[strings.LastIndex(host, ".")+1:]
	if len(host) > 128 || strings.Trim(last, "abcdefghijklmnopqrstuvwxyz") != "" {
		return fmt.Errorf("%w: ALB host must be at most 128 chars with an alphabetic final label", ErrInvalidHostname)
	}
	return nil
}

// Hostname derives the deterministic host <project>.<base-domain>. The host is
// never accepted from a request body.
func Hostname(project, baseDomain string) (string, error) {
	if err := ValidateProject(project); err != nil {
		return "", err
	}
	if err := ValidateHostNamespace(baseDomain); err != nil {
		return "", err
	}
	host := project + "." + baseDomain
	if len(host) > MaxDNSNameLength {
		return "", fmt.Errorf("%w: %q exceeds %d characters", ErrInvalidHostname, host, MaxDNSNameLength)
	}
	if err := ValidateHostname(host); err != nil {
		return "", err
	}
	return host, nil
}

// VerifyHostname verifies that an existing host rule names exactly the host
// derived for this project. A mismatch belongs to another project and must not
// be mutated or reused.
func VerifyHostname(project, baseDomain, existing string) error {
	want, err := Hostname(project, baseDomain)
	if err != nil {
		return err
	}
	if existing != want {
		return fmt.Errorf("%w: existing %q, want %q", ErrHostConflict, existing, want)
	}
	return nil
}

// TargetGroupName derives a deterministic, readable, collision-resistant name:
//
//	tg-<prefix>-<truncated project>-<16 hex chars of sha256(project)>
//
// The suffix is 64 bits of the project hash. The result is always at most 32
// characters. The project portion is truncated only when needed, and trailing
// hyphens left by truncation are removed. The stable hash keeps names distinct
// when projects share a long prefix.
//
// No finite hash can guarantee uniqueness. A name is therefore only one half of
// ownership: adapters MUST call VerifyTargetGroupOwnership, which checks both
// the deterministic name and the project tag, before reusing a target group.
func TargetGroupName(prefix, project string) (string, error) {
	if !prefixRe.MatchString(prefix) {
		return "", fmt.Errorf("%w: prefix %q must be 1-8 lowercase alphanumerics or '-'", ErrInvalidProject, prefix)
	}
	if err := ValidateProject(project); err != nil {
		return "", err
	}

	const hashHexLen = 16                                       // 64 bits
	const fixed = len("tg-") + len("-") + len("-") + hashHexLen // two separators and the hash
	budget := MaxTargetGroupNameLength - len(prefix) - fixed
	if budget < 1 {
		return "", fmt.Errorf("%w: prefix %q leaves no readable project budget", ErrInvalidProject, prefix)
	}

	short := project
	if len(short) > budget {
		short = strings.TrimRight(short[:budget], "-")
	}
	if short == "" {
		return "", fmt.Errorf("%w: project %q has no usable name after truncation", ErrInvalidProject, project)
	}

	sum := sha256.Sum256([]byte(project))
	name := "tg-" + prefix + "-" + short + "-" + hex.EncodeToString(sum[:hashHexLen/2])
	if len(name) > MaxTargetGroupNameLength {
		return "", fmt.Errorf("%w: derived name %q exceeds %d characters", ErrInvalidProject, name, MaxTargetGroupNameLength)
	}
	return name, nil
}

// TargetGroupIdentity is the observed identity of an existing target group.
// ProjectTag is the deployer ownership tag; a missing tag is empty.
type TargetGroupIdentity struct {
	Name       string
	ProjectTag string
}

// VerifyTargetGroupOwnership is the single ownership check adapters MUST call
// before reusing an existing target group. It requires both the deterministic
// name derived for this project and a matching project ownership tag. A
// missing, empty, or different tag fails closed with ErrTargetGroupConflict, as
// does a name mismatch. A finite hash can collide, so a matching name alone
// never proves ownership.
func VerifyTargetGroupOwnership(prefix, project string, existing TargetGroupIdentity) error {
	if err := verifyTargetGroupName(prefix, project, existing.Name); err != nil {
		return err
	}
	return verifyProjectTag(project, existing.ProjectTag)
}

// verifyTargetGroupName checks that an existing target-group name is exactly
// the deterministic name derived for this project.
func verifyTargetGroupName(prefix, project, existing string) error {
	want, err := TargetGroupName(prefix, project)
	if err != nil {
		return err
	}
	if existing != want {
		return fmt.Errorf("%w: existing target-group name %q, want %q", ErrTargetGroupConflict, existing, want)
	}
	return nil
}

// verifyProjectTag checks the ownership tag on an existing target group. A
// missing or different owner fails closed; the allocator must not adopt or
// mutate another project's resource.
func verifyProjectTag(project, tagValue string) error {
	if err := ValidateProject(project); err != nil {
		return err
	}
	if tagValue != project {
		return fmt.Errorf("%w: owner tag %q, want %q", ErrTargetGroupConflict, tagValue, project)
	}
	return nil
}
