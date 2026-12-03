package deploymentqueue

import (
	"encoding/json"
	"strings"
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
)

func validStaticRequest() RequestV1 {
	return RequestV1{Version: VersionV1, DeploymentID: "dep-01", ProjectKey: "proj-abc", BuildNumber: 8, Generation: 12, Type: TypeStatic, ArtifactKey: "artifacts/proj-abc/sha256-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.tar.gz"}
}

func TestRequestV1ValidatesStaticAndDynamicReferences(t *testing.T) {
	static := validStaticRequest()
	if err := static.Validate(); err != nil {
		t.Fatalf("static request rejected: %v", err)
	}
	body, err := json.Marshal(static)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeV1(body)
	if err != nil || decoded != static {
		t.Fatalf("DecodeV1() = %+v, %v", decoded, err)
	}
	dynamic := RequestV1{Version: VersionV1, DeploymentID: "dep-02", ProjectKey: "proj-abc", BuildNumber: 9, Generation: 13, Type: TypeDynamic, ImageDigest: "sha256:" + strings.Repeat("b", 64)}
	if err := dynamic.Validate(); err != nil {
		t.Fatalf("dynamic request rejected: %v", err)
	}
}

func TestRequestV1RejectsMissingOrContradictoryArtifactReferences(t *testing.T) {
	base := validStaticRequest()
	cases := []struct {
		name   string
		mutate func(*RequestV1)
	}{
		{"missing artifact", func(r *RequestV1) { r.ArtifactKey = "" }},
		{"both references", func(r *RequestV1) { r.ImageDigest = "sha256:" + strings.Repeat("b", 64) }},
		{"wrong project namespace", func(r *RequestV1) {
			r.ArtifactKey = "artifacts/other/sha256-aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa.tar.gz"
		}},
		{"bad digest", func(r *RequestV1) { r.ArtifactKey = "artifacts/proj-abc/sha256-short.tar.gz" }},
		{"zero build number", func(r *RequestV1) { r.BuildNumber = 0 }},
		{"invalid project key", func(r *RequestV1) { r.ProjectKey = "../bad" }},
		{"negative generation", func(r *RequestV1) { r.Generation = -1 }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			request := base
			tc.mutate(&request)
			if err := request.Validate(); err == nil {
				t.Fatalf("Validate accepted %s", tc.name)
			}
		})
	}
	badDynamic := RequestV1{Version: VersionV1, DeploymentID: "dep-1", ProjectKey: "proj-abc", BuildNumber: 1, Type: TypeDynamic, ImageDigest: "sha256:short"}
	if err := badDynamic.Validate(); err == nil {
		t.Fatal("Validate accepted malformed dynamic image digest")
	}
}

func TestDecodeV1RejectsUnknownFieldsAndWrongVersion(t *testing.T) {
	body, err := json.Marshal(validStaticRequest())
	if err != nil {
		t.Fatal(err)
	}
	unknown := append(body[:len(body)-1], []byte(`,"unexpected":true}`)...)
	if _, err := DecodeV1(unknown); err == nil {
		t.Fatal("DecodeV1 accepted an unknown property")
	}
	wrongVersion := validStaticRequest()
	wrongVersion.Version = 2
	body, _ = json.Marshal(wrongVersion)
	if _, err := DecodeV1(body); err == nil {
		t.Fatal("DecodeV1 accepted an unsupported version")
	}
}

func TestValidateMetadataRejectsMismatchedQueueEnvelope(t *testing.T) {
	request := validStaticRequest()
	if err := ValidateMetadata(request, "application/json", request.DeploymentID, request.DeploymentID, amqp.Table{HeaderVersion: int32(VersionV1)}); err != nil {
		t.Fatal(err)
	}
	if err := ValidateMetadata(request, "application/json", "different", request.DeploymentID, amqp.Table{HeaderVersion: int32(VersionV1)}); err == nil {
		t.Fatal("ValidateMetadata accepted a mismatched message ID")
	}
	if err := ValidateMetadata(request, "text/plain", request.DeploymentID, request.DeploymentID, amqp.Table{HeaderVersion: int32(VersionV1)}); err == nil {
		t.Fatal("ValidateMetadata accepted an invalid content type")
	}
}

func TestPublishingV1UsesPersistentEnvelopeAndStableIdentity(t *testing.T) {
	request := validStaticRequest()
	publication, err := Publishing(request)
	if err != nil {
		t.Fatal(err)
	}
	if publication.ContentType != "application/json" || publication.DeliveryMode != amqp.Persistent || publication.MessageId != request.DeploymentID || publication.CorrelationId != request.DeploymentID || publication.Headers[HeaderVersion] != int32(VersionV1) {
		t.Fatalf("unexpected deployment request envelope: %+v", publication)
	}
}
