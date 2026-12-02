package domain

import "errors"

var (
	ErrInvalidName       = errors.New("invalid project name")
	ErrInvalidVersion    = errors.New("invalid version")
	ErrInvalidType       = errors.New("invalid deploy type")
	ErrInvalidRequest    = errors.New("invalid deploy request")
	ErrInvalidInput      = errors.New("invalid input")
	ErrInvalidPath       = errors.New("invalid path")
	ErrInvalidDigestPath = errors.New("invalid digest path")
	ErrInvalidDigest     = errors.New("invalid digest")
	ErrImageNotFound     = errors.New("image digest not found in the trusted repository")
	ErrLocked            = errors.New("deployment already in progress")
	ErrReleaseNotFound   = errors.New("release not found")
	ErrRollbackFailed    = errors.New("deployment rollback failed")
	// ErrRecoveryRequired means remote changes or persistence are uncertain.
	// The project lock must remain held until explicit operator reconciliation.
	ErrRecoveryRequired = errors.New("deployment requires operator recovery")
)
