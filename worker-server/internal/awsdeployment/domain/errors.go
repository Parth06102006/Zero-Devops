// Package domain defines the release model and deployment interfaces.
package domain

import "errors"

var (
	// ErrInvalidName indicates a name outside the supported project naming rules.
	ErrInvalidName = errors.New("invalid project name")
	// ErrInvalidVersion indicates a build number outside the accepted range.
	ErrInvalidVersion = errors.New("invalid version")
	// ErrInvalidType indicates an unsupported deployment type.
	ErrInvalidType = errors.New("invalid deploy type")
	// ErrInvalidRequest indicates inconsistent deployment request fields.
	ErrInvalidRequest = errors.New("invalid deploy request")
	// ErrInvalidInput indicates an invalid deployment input.
	ErrInvalidInput = errors.New("invalid input")
	// ErrInvalidPath indicates a path outside the supported format.
	ErrInvalidPath = errors.New("invalid path")
	// ErrInvalidDigestPath indicates an unusable local digest path.
	ErrInvalidDigestPath = errors.New("invalid digest path")
	// ErrInvalidDigest indicates an invalid image digest.
	ErrInvalidDigest = errors.New("invalid digest")
	// ErrImageNotFound indicates the requested image is absent from the trusted repository.
	ErrImageNotFound = errors.New("image digest not found in the trusted repository")
	// ErrLocked indicates that the deployment lock is already held.
	ErrLocked = errors.New("deployment already in progress")
	// ErrReleaseNotFound indicates that a requested release has no stored record.
	ErrReleaseNotFound = errors.New("release not found")
	// ErrRollbackFailed indicates that restoration of a previous release failed.
	ErrRollbackFailed = errors.New("deployment rollback failed")
	// ErrRecoveryRequired means remote changes or persistence are uncertain.
	// The project lock must remain held until explicit operator reconciliation.
	ErrRecoveryRequired = errors.New("deployment requires operator recovery")
)
