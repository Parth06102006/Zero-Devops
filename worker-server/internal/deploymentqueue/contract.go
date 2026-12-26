// Package deploymentqueue defines the contract for queued deployment requests.
package deploymentqueue

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"

	amqp "github.com/rabbitmq/amqp091-go"
)

const contentTypeJSON = "application/json"

const (
	// VersionV1 identifies version one of the deployment queue contract.
	VersionV1 = 1
	// HeaderVersion is the AMQP header that carries the contract version.
	HeaderVersion = "schema_version"
	// TypeStatic identifies a static artifact request.
	TypeStatic = "static"
	// TypeDynamic identifies a container image request.
	TypeDynamic = "dynamic"
)

var (
	projectKeyPattern   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,37}[a-z0-9]$`)
	deploymentIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
	staticKeyPattern    = regexp.MustCompile(`^artifacts/([a-z0-9][a-z0-9-]{0,37}[a-z0-9])/sha256-([0-9a-f]{64})\.tar\.gz$`)
	imageDigestPattern  = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// RequestV1 is the immutable build-to-deploy handoff. It contains references,
// never artifact bodies or credentials.
type RequestV1 struct {
	Version      int    `json:"version"`
	DeploymentID string `json:"deployment_id"`
	ProjectKey   string `json:"project_key"`
	BuildNumber  int64  `json:"build_number"`
	Generation   int64  `json:"generation"`
	Type         string `json:"type"`
	ArtifactKey  string `json:"artifact_key,omitempty"`
	ImageDigest  string `json:"image_digest,omitempty"`
}

// Validate checks the deployment request and its artifact identity.
func (r RequestV1) Validate() error {
	if r.Version != VersionV1 || !deploymentIDPattern.MatchString(r.DeploymentID) || !projectKeyPattern.MatchString(r.ProjectKey) ||
		r.BuildNumber < 1 || r.Generation < 1 {
		return errors.New("deployment request has invalid version, identity, build number or generation")
	}
	switch r.Type {
	case TypeStatic:
		matches := staticKeyPattern.FindStringSubmatch(r.ArtifactKey)
		if len(matches) != 3 || matches[1] != r.ProjectKey || r.ImageDigest != "" {
			return errors.New("static deployment requires only a project-scoped SHA-256 artifact key")
		}
	case TypeDynamic:
		if r.ArtifactKey != "" || !imageDigestPattern.MatchString(r.ImageDigest) {
			return errors.New("dynamic deployment requires only an immutable SHA-256 image digest")
		}
	default:
		return fmt.Errorf("deployment request has unknown type %q", r.Type)
	}
	return nil
}

// DecodeV1 decodes and validates a version-one deployment request.
func DecodeV1(body []byte) (RequestV1, error) {
	var request RequestV1
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&request); err != nil {
		return RequestV1{}, fmt.Errorf("decode deployment request: %w", err)
	}
	var trailing any
	if err := decoder.Decode(&trailing); !errors.Is(err, io.EOF) {
		if err == nil {
			return RequestV1{}, errors.New("decode deployment request: multiple JSON values")
		}
		return RequestV1{}, fmt.Errorf("decode deployment request trailing data: %w", err)
	}
	if err := request.Validate(); err != nil {
		return RequestV1{}, err
	}
	return request, nil
}

// Publishing constructs an AMQP publication for a deployment request.
func Publishing(request RequestV1) (amqp.Publishing, error) {
	if err := request.Validate(); err != nil {
		return amqp.Publishing{}, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return amqp.Publishing{}, fmt.Errorf("encode deployment request: %w", err)
	}
	return amqp.Publishing{
		ContentType: contentTypeJSON, DeliveryMode: amqp.Persistent,
		MessageId: request.DeploymentID, CorrelationId: request.DeploymentID,
		Headers: amqp.Table{HeaderVersion: int32(VersionV1)}, Body: body,
	}, nil
}

// ValidateMetadata checks queue metadata against the deployment request.
func ValidateMetadata(request RequestV1, contentType, messageID, correlationID string, headers amqp.Table) error {
	if contentType != contentTypeJSON || messageID != request.DeploymentID || correlationID != request.DeploymentID || headers == nil {
		return errors.New("deployment request AMQP metadata does not match body")
	}
	version, ok := headers[HeaderVersion].(int32)
	if !ok || version != VersionV1 {
		return errors.New("deployment request AMQP schema version is missing or invalid")
	}
	return nil
}

// ParseArtifactKey validates and parses a content-addressed archive key.
func ParseArtifactKey(key string) (string, string, error) {
	matches := staticKeyPattern.FindStringSubmatch(strings.TrimSpace(key))
	if len(matches) != 3 {
		return "", "", errors.New("invalid static artifact key")
	}
	return matches[1], matches[2], nil
}
