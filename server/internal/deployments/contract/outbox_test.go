package contract

import (
	"encoding/json"
	"testing"
)

func TestEncodeOutboxV3IncludesRequiredDeploymentMetadata(t *testing.T) {
	version, body, err := EncodeOutboxV3(validRequest(), true, 8)
	if err != nil {
		t.Fatal(err)
	}
	if version != VersionV3 {
		t.Fatalf("version = %d, want %d", version, VersionV3)
	}
	got, err := DecodeV3(body)
	if err != nil {
		t.Fatal(err)
	}
	if got.BuildNumber != 8 || got.AWSProjectKey != "proj-01j5xyzabc123" || got.Dockerfile == nil || !*got.Dockerfile {
		t.Fatalf("V3 metadata = %+v", got)
	}
}

func TestEncodeOutboxV3RejectsMissingBuildNumber(t *testing.T) {
	if _, _, err := EncodeOutboxV3(validRequest(), false, 0); err == nil {
		t.Fatal("EncodeOutboxV3 accepted build number zero")
	}
}

func TestEncodeOutboxV3RejectsGenerationZero(t *testing.T) {
	request := validRequest()
	request.Generation = 0
	if _, _, err := EncodeOutboxV3(request, false, 1); err == nil {
		t.Fatal("EncodeOutboxV3 accepted generation zero")
	}
}

func TestOutboxDockerfileSelection(t *testing.T) {
	for _, optIn := range []bool{false, true} {
		req := validRequest()
		version, body, err := EncodeOutbox(req, optIn)
		if err != nil {
			t.Fatal(err)
		}
		wantVersion := VersionV1
		if optIn {
			wantVersion = VersionV2
		}
		if version != wantVersion {
			t.Fatalf("opt-in %t: version = %d, want %d", optIn, version, wantVersion)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(body, &fields); err != nil {
			t.Fatal(err)
		}
		if optIn && string(fields["dockerfile"]) != "true" || !optIn && fields["dockerfile"] != nil {
			t.Fatal("unexpected Dockerfile flag on the wire")
		}
		pub, err := PublishingOutbox(version, body)
		if err != nil {
			t.Fatal(err)
		}
		header, ok := pub.Headers[HeaderVersion].(int32)
		if !ok || int(header) != version || pub.MessageId != req.EventID || pub.CorrelationId != req.CorrelationID {
			t.Fatal("outbox envelope changed message identity")
		}
		if optIn {
			if _, err := PublishingOutbox(VersionV1, body); err == nil {
				t.Fatal("accepted a V2 payload in a V1 outbox row")
			}
			if _, err := PublishingOutbox(version, append(body, []byte(` {}`)...)); err == nil {
				t.Fatal("accepted trailing JSON")
			}
			delete(fields, "dockerfile")
			body, _ = json.Marshal(fields)
			if _, err := PublishingOutbox(version, body); err == nil {
				t.Fatal("accepted V2 without selection")
			}
		}
	}
}
