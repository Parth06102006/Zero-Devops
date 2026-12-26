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

var awsProjectKeyPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,37}[a-z0-9]$`)

// BuildRequestV3 adds immutable deployment metadata to the V2 build request.
type BuildRequestV3 struct {
	BuildRequestV1
	Dockerfile    *bool  `json:"dockerfile"`
	BuildNumber   int64  `json:"build_number"`
	AWSProjectKey string `json:"aws_project_key"`
}

// Validate checks build metadata required by the AWS deployment worker.
func (b BuildRequestV3) Validate() error {
	if b.Version != VersionV3 {
		return fmt.Errorf("unsupported deploy.jobs version %d (want %d)", b.Version, VersionV3)
	}
	if b.Dockerfile == nil {
		return errors.New("dockerfile is required for V3")
	}
	base := b.BuildRequestV1
	base.Version = VersionV1
	if err := base.Validate(); err != nil {
		return err
	}
	if b.BuildNumber < 1 {
		return errors.New("build_number must be >= 1")
	}
	if b.Generation < 1 {
		return errors.New("generation must be >= 1 for V3")
	}
	if !awsProjectKeyPattern.MatchString(b.AWSProjectKey) {
		return errors.New("aws_project_key must be a lowercase DNS label of 2-39 characters")
	}
	return nil
}

// DecodeV3 strictly decodes and validates a V3 build request.
func DecodeV3(body []byte) (BuildRequestV3, error) {
	var req BuildRequestV3
	decoder := json.NewDecoder(bytes.NewReader(body))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&req); err != nil {
		return BuildRequestV3{}, fmt.Errorf("decode deploy.jobs V3 body: %w", err)
	}
	if !errors.Is(decoder.Decode(new(json.RawMessage)), io.EOF) {
		return BuildRequestV3{}, errors.New("unexpected data after deploy.jobs V3 body")
	}
	if err := req.Validate(); err != nil {
		return BuildRequestV3{}, err
	}
	return req, nil
}

// ValidateMetadataV3 checks the AMQP envelope against the immutable V3 body.
func ValidateMetadataV3(req BuildRequestV3, contentType, messageID, correlationID string, headers amqp.Table) error {
	base := req.BuildRequestV1
	base.Version = VersionV1
	if err := ValidateMetadata(base, contentType, messageID, correlationID, nil); err != nil {
		return err
	}
	if messageID == "" || messageID != req.EventID || correlationID == "" || correlationID != req.CorrelationID {
		return errors.New("V3 AMQP message and correlation IDs are required and must match the body")
	}
	if headers == nil {
		return errors.New("V3 AMQP schema version header is required")
	}
	version, ok := headers[HeaderVersion].(int32)
	if !ok || int(version) != VersionV3 {
		return fmt.Errorf("header %s must be int32(%d)", HeaderVersion, VersionV3)
	}
	return nil
}

// PublishingV3 builds the persistent AMQP envelope for a validated V3 request.
func PublishingV3(req BuildRequestV3) (amqp.Publishing, error) {
	if err := req.Validate(); err != nil {
		return amqp.Publishing{}, err
	}
	body, err := json.Marshal(req)
	if err != nil {
		return amqp.Publishing{}, fmt.Errorf("marshal deploy.jobs V3 request: %w", err)
	}
	return amqp.Publishing{
		ContentType: ContentTypeJSON, ContentEncoding: contentEncodingUTF8, DeliveryMode: amqp.Persistent,
		MessageId: req.EventID, CorrelationId: req.CorrelationID,
		Headers: amqp.Table{HeaderVersion: int32(VersionV3)}, Body: body,
	}, nil
}
