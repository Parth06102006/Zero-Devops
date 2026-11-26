package contract

import (
	"encoding/json"
	"testing"
)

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
