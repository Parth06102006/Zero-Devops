package worker

import (
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestDecodeBuildDeliveryAcceptsV3BuildMetadata(t *testing.T) {
	body := []byte(`{"version":3,"event_id":"event-1","deployment_id":"dep-1","project_id":"proj-01J5XYZABC123","installation_id":12,"repository_id":34,"clone_url":"https://github.com/acme/web.git","commit_sha":"0123456789abcdef0123456789abcdef01234567","trigger":"manual","generation":7,"retry_count":0,"correlation_id":"req-1","configuration":{"executable":"npm","args":["run","build"],"working_dir":".","scanner_policy_version":"v1"},"dockerfile":true,"build_number":8,"aws_project_key":"proj-01j5xyzabc123"}`)
	message := amqp.Delivery{Body: body, ContentType: "application/json", MessageId: "event-1", CorrelationId: "req-1", Headers: amqp.Table{"x-contract-version": int32(3)}}

	request, _, requestV3, err := decodeBuildDelivery(message)
	if err != nil {
		t.Fatalf("decodeBuildDelivery(V3) error = %v", err)
	}
	if request.DeploymentID != "dep-1" || request.Version != 3 || requestV3.BuildNumber != 8 || requestV3.AWSProjectKey != "proj-01j5xyzabc123" {
		t.Fatalf("decoded V3 request = %+v", request)
	}
}

func TestDecodeBuildDeliveryRejectsV3BadEnvelopeAndFields(t *testing.T) {
	base := `{"version":3,"event_id":"event-1","deployment_id":"dep-1","project_id":"proj-01J5XYZABC123","installation_id":12,"repository_id":34,"clone_url":"https://github.com/acme/web.git","commit_sha":"0123456789abcdef0123456789abcdef01234567","trigger":"manual","generation":7,"retry_count":0,"correlation_id":"req-1","configuration":{"executable":"npm","args":["run","build"],"working_dir":".","scanner_policy_version":"v1"},"dockerfile":false,"build_number":8,"aws_project_key":"proj-01j5xyzabc123"}`
	for _, tc := range []struct {
		name, body, contentType string
		headers                 map[string]any
	}{
		{"unknown field", base[:len(base)-1] + `,"unexpected":true}`, "application/json", map[string]any{"x-contract-version": int32(3)}},
		{"missing build number", `{"version":3,"event_id":"event-1","deployment_id":"dep-1","project_id":"proj-01J5XYZABC123","installation_id":12,"repository_id":34,"clone_url":"https://github.com/acme/web.git","commit_sha":"0123456789abcdef0123456789abcdef01234567","trigger":"manual","generation":7,"retry_count":0,"correlation_id":"req-1","configuration":{"executable":"npm","args":["run","build"],"working_dir":".","scanner_policy_version":"v1"},"dockerfile":false,"aws_project_key":"proj-01j5xyzabc123"}`, "application/json", map[string]any{"x-contract-version": int32(3)}},
		{"wrong header version", base, "application/json", map[string]any{"x-contract-version": int32(2)}},
		{"wrong content type", base, "text/plain", map[string]any{"x-contract-version": int32(3)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			message := amqp.Delivery{Body: []byte(tc.body), ContentType: tc.contentType, MessageId: "event-1", CorrelationId: "req-1", Headers: amqp.Table(tc.headers)}
			if _, _, _, err := decodeBuildDelivery(message); err == nil {
				t.Fatalf("decodeBuildDelivery(%s) unexpectedly succeeded", tc.name)
			}
		})
	}
}
