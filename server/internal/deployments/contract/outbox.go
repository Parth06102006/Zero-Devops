package contract

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	amqp "github.com/rabbitmq/amqp091-go"
)

// VersionV2 adds explicit Dockerfile selection without extending legacy V1 messages.
const VersionV2 = 2

type buildRequestV2 struct {
	BuildRequestV1
	Dockerfile *bool `json:"dockerfile"`
}

// EncodeOutbox snapshots the build selection in the transaction that accepts the build.
func EncodeOutbox(req BuildRequestV1, dockerfile bool) (version int, payload []byte, err error) {
	if err := req.Validate(); err != nil {
		return 0, nil, err
	}
	if dockerfile {
		req.Version = VersionV2
		body, err := json.Marshal(buildRequestV2{BuildRequestV1: req, Dockerfile: &dockerfile})
		return VersionV2, body, err
	}
	body, err := json.Marshal(req)
	return VersionV1, body, err
}

// EncodeOutboxV3 snapshots the build and deployment metadata atomically with acceptance.
func EncodeOutboxV3(req BuildRequestV1, dockerfile bool, buildNumber int64) (version int, payload []byte, err error) {
	req.Version = VersionV1
	selectedDockerfile := dockerfile
	v3 := BuildRequestV3{
		BuildRequestV1: req,
		Dockerfile:     &selectedDockerfile,
		BuildNumber:    buildNumber,
		AWSProjectKey:  strings.ToLower(req.ProjectID),
	}
	v3.Version = VersionV3
	if err := v3.Validate(); err != nil {
		return 0, nil, err
	}
	body, err := json.Marshal(v3)
	return VersionV3, body, err
}

// PublishingOutbox validates the stored row's version before publishing the immutable snapshot.
func PublishingOutbox(version int, body []byte) (amqp.Publishing, error) {
	switch version {
	case VersionV1:
		req, err := DecodeV1(body)
		if err != nil {
			return amqp.Publishing{}, err
		}
		return Publishing(req)
	case VersionV2:
		return publishingV2(body)
	case VersionV3:
		return publishingV3(body)
	default:
		return amqp.Publishing{}, fmt.Errorf("message version %d is not supported", version)
	}
}

func publishingV3(body []byte) (amqp.Publishing, error) {
	req, err := DecodeV3(body)
	if err != nil {
		return amqp.Publishing{}, err
	}
	encoded, err := json.Marshal(req)
	if err != nil {
		return amqp.Publishing{}, err
	}
	return amqp.Publishing{
		ContentType: ContentTypeJSON, ContentEncoding: contentEncodingUTF8, DeliveryMode: amqp.Persistent,
		MessageId: req.EventID, CorrelationId: req.CorrelationID,
		Headers: amqp.Table{HeaderVersion: int32(VersionV3)}, Body: encoded,
	}, nil
}

func publishingV2(body []byte) (amqp.Publishing, error) {
	var req buildRequestV2
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return amqp.Publishing{}, fmt.Errorf("decode deploy.jobs V2 body: %w", err)
	}
	if !errors.Is(dec.Decode(new(json.RawMessage)), io.EOF) {
		return amqp.Publishing{}, errors.New("unexpected data after deploy.jobs V2 body")
	}
	if req.Version != VersionV2 || req.Dockerfile == nil {
		return amqp.Publishing{}, errors.New("deploy.jobs V2 requires version 2 and explicit dockerfile selection")
	}
	base := req.BuildRequestV1
	base.Version = VersionV1
	message, err := Publishing(base)
	if err != nil {
		return amqp.Publishing{}, err
	}
	message.Body = body
	message.Headers[HeaderVersion] = int32(VersionV2)
	return message, nil
}
