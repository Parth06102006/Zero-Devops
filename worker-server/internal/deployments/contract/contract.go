// Package contract defines the versioned deploy.jobs RabbitMQ message contract
// shared between the server (producer) and worker-server (consumer).
//
// The single source of truth is the JSON Schema at the repo root:
// schemas/deploy-jobs-v1.schema.json. This package is the Go implementation of
// that schema and must stay in sync with it — any breaking change is a new
// version (V2) shipped alongside V1 for a bounded migration window, never an
// edit to V1 in place.
package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"

	amqp "github.com/rabbitmq/amqp091-go"
)

// VersionV1 remains immutable; V2 adds an explicit Dockerfile opt-in.
const (
	VersionV1 = 1
	VersionV2 = 2
	VersionV3 = 3
)

// HeaderVersion is the AMQP header key that carries the contract version. It is
// an advisory routing aid; the body "version" field is authoritative.
const HeaderVersion = "x-contract-version"

// ContentTypeJSON is the AMQP Content-Type for deploy.jobs message bodies.
const ContentTypeJSON = "application/json"
const contentEncodingUTF8 = "utf-8"

// Trigger values for a build request.
const (
	TriggerManual      = "manual"
	TriggerWebhookPush = "webhook_push"
)

var commitSHAPattern = regexp.MustCompile(`^[0-9a-f]{40}$`)

// BuildRequestV1 is an immutable deploy.jobs job. Every field is supplied by
// the server at publish time; CommitSHA is mandatory and authoritative — the
// worker checks out this exact commit, never a moving branch head.
type BuildRequestV1 struct {
	Version        int           `json:"version"`
	EventID        string        `json:"event_id"`
	DeploymentID   string        `json:"deployment_id"`
	ProjectID      string        `json:"project_id"`
	InstallationID int64         `json:"installation_id"`
	RepositoryID   int64         `json:"repository_id"`
	CloneURL       string        `json:"clone_url"`
	CommitSHA      string        `json:"commit_sha"`
	RequestedRef   string        `json:"requested_ref,omitempty"`
	Trigger        string        `json:"trigger"`
	Generation     int64         `json:"generation"`
	RetryCount     int           `json:"retry_count"`
	CorrelationID  string        `json:"correlation_id"`
	Configuration  Configuration `json:"configuration"`
}

// BuildRequestV2 preserves the V1 fields while adding an explicit Dockerfile opt-in.
// V1 remains accepted and unchanged during the compatibility window.
type BuildRequestV2 struct {
	BuildRequestV1
	Dockerfile *bool `json:"dockerfile"`
}

// Configuration is the approved, policy-validated build configuration snapshot.
// It is a structured command (executable + argument array + working directory),
// never an arbitrary shell string.
type Configuration struct {
	Executable           string   `json:"executable"`
	Args                 []string `json:"args"`
	WorkingDir           string   `json:"working_dir"`
	ScannerPolicyVersion string   `json:"scanner_policy_version"`
}

// Validate enforces the V1 schema's required fields and constraints. It is the
// Go mirror of schemas/deploy-jobs-v1.schema.json and must not diverge.
func (b BuildRequestV1) Validate() error {
	switch {
	case b.Version != VersionV1:
		return fmt.Errorf("unsupported deploy.jobs version %d (want %d)", b.Version, VersionV1)
	case b.EventID == "":
		return errors.New("event_id is required")
	case b.DeploymentID == "":
		return errors.New("deployment_id is required")
	case b.ProjectID == "":
		return errors.New("project_id is required")
	case b.InstallationID <= 0:
		return errors.New("installation_id is required")
	case b.RepositoryID <= 0:
		return errors.New("repository_id is required")
	case b.CloneURL == "":
		return errors.New("clone_url is required")
	case !commitSHAPattern.MatchString(b.CommitSHA):
		return errors.New("commit_sha must be a 40-character lowercase hex SHA")
	case b.Trigger != TriggerManual && b.Trigger != TriggerWebhookPush:
		return fmt.Errorf("trigger must be %q or %q, got %q", TriggerManual, TriggerWebhookPush, b.Trigger)
	case b.Generation < 0:
		return errors.New("generation must be >= 0")
	case b.RetryCount < 0:
		return errors.New("retry_count must be >= 0")
	case b.CorrelationID == "":
		return errors.New("correlation_id is required")
	case b.Configuration.Executable == "":
		return errors.New("configuration.executable is required")
	case b.Configuration.Args == nil:
		return errors.New("configuration.args is required")
	case b.Configuration.WorkingDir == "":
		return errors.New("configuration.working_dir is required")
	case b.Configuration.ScannerPolicyVersion == "":
		return errors.New("configuration.scanner_policy_version is required")
	}
	return nil
}

// Validate enforces V2 without weakening the immutable V1 field constraints.
func (b BuildRequestV2) Validate() error {
	if b.Version != VersionV2 {
		return fmt.Errorf("unsupported deploy.jobs version %d (want %d)", b.Version, VersionV2)
	}
	if b.Dockerfile == nil {
		return errors.New("dockerfile is required for V2")
	}
	v1 := b.BuildRequestV1
	v1.Version = VersionV1
	return v1.Validate()
}

// DecodeV2 decodes and validates a deploy.jobs V2 message body.
func DecodeV2(body []byte) (BuildRequestV2, error) {
	var req BuildRequestV2
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return BuildRequestV2{}, fmt.Errorf("decode deploy.jobs V2 body: %w", err)
	}
	if !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) {
		return BuildRequestV2{}, errors.New("unexpected data after deploy.jobs V2 body")
	}
	if err := req.Validate(); err != nil {
		return BuildRequestV2{}, err
	}
	return req, nil
}

// DecodeV1 decodes and validates a deploy.jobs V1 message body. Malformed or
// unsupported messages return an error so callers can reject them (route to the
// DLQ) instead of falling back to legacy behavior.
func DecodeV1(body []byte) (BuildRequestV1, error) {
	var req BuildRequestV1
	if err := json.Unmarshal(body, &req); err != nil {
		return BuildRequestV1{}, fmt.Errorf("decode deploy.jobs V1 body: %w", err)
	}
	if err := req.Validate(); err != nil {
		return BuildRequestV1{}, err
	}
	return req, nil
}

// ValidateMetadata checks the AMQP envelope against the body. The body is
// authoritative; envelope mismatches are treated as contract violations.
func ValidateMetadata(req BuildRequestV1, contentType, messageID, correlationID string, headers amqp.Table) error {
	if contentType != ContentTypeJSON {
		return fmt.Errorf("unexpected content type %q", contentType)
	}
	if messageID != "" && messageID != req.EventID {
		return fmt.Errorf("message_id %q does not match event_id %q", messageID, req.EventID)
	}
	if correlationID != "" && correlationID != req.CorrelationID {
		return fmt.Errorf("correlation_id %q does not match body correlation_id %q", correlationID, req.CorrelationID)
	}
	if headers != nil {
		if h, ok := headers[HeaderVersion]; ok && h != nil {
			v, ok := h.(int32)
			if !ok {
				return fmt.Errorf("header %s has unsupported type %T", HeaderVersion, h)
			}
			if int(v) != VersionV1 {
				return fmt.Errorf("header %s is %d, want %d", HeaderVersion, v, VersionV1)
			}
		}
	}
	return nil
}

// ValidateMetadataV2 checks the V2 envelope against the immutable body.
func ValidateMetadataV2(req BuildRequestV2, contentType, messageID, correlationID string, headers amqp.Table) error {
	v1 := req.BuildRequestV1
	if err := ValidateMetadata(v1, contentType, messageID, correlationID, nil); err != nil {
		return err
	}
	if headers != nil {
		if h, ok := headers[HeaderVersion]; ok && h != nil {
			v, ok := h.(int32)
			if !ok || int(v) != VersionV2 {
				return fmt.Errorf("header %s must be int32(%d)", HeaderVersion, VersionV2)
			}
		}
	}
	return nil
}

// PublishingV2 builds the AMQP envelope for a validated V2 request.
func PublishingV2(req BuildRequestV2) (amqp.Publishing, error) {
	if err := req.Validate(); err != nil {
		return amqp.Publishing{}, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return amqp.Publishing{}, fmt.Errorf("marshal deploy.jobs V2 request: %w", err)
	}
	return amqp.Publishing{
		ContentType: ContentTypeJSON, ContentEncoding: contentEncodingUTF8, DeliveryMode: amqp.Persistent,
		MessageId: req.EventID, CorrelationId: req.CorrelationID,
		Headers: amqp.Table{HeaderVersion: int32(VersionV2)}, Body: body,
	}, nil
}

// Publishing builds the AMQP envelope for a validated V1 request.
func Publishing(req BuildRequestV1) (amqp.Publishing, error) {
	if err := req.Validate(); err != nil {
		return amqp.Publishing{}, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return amqp.Publishing{}, fmt.Errorf("marshal deploy.jobs V1 request: %w", err)
	}
	return amqp.Publishing{
		ContentType:     ContentTypeJSON,
		ContentEncoding: contentEncodingUTF8,
		DeliveryMode:    amqp.Persistent,
		MessageId:       req.EventID,
		CorrelationId:   req.CorrelationID,
		// AMQP field tables decode signed integer headers as int32.
		Headers: amqp.Table{HeaderVersion: int32(VersionV1)},
		Body:    body,
	}, nil
}
