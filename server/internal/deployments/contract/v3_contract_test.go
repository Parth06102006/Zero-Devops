package contract

import (
	"encoding/json"
	"testing"
)

func TestPublishingOutboxV3EmitsStrictVersionedEnvelope(t *testing.T) {
	body := []byte(`{"version":3,"event_id":"event-1","deployment_id":"dep-1","project_id":"proj-01J5XYZABC123","installation_id":12,"repository_id":34,"clone_url":"https://github.com/acme/web.git","commit_sha":"0123456789abcdef0123456789abcdef01234567","trigger":"manual","generation":7,"retry_count":0,"correlation_id":"req-1","configuration":{"executable":"npm","args":["run","build"],"working_dir":".","scanner_policy_version":"v1"},"dockerfile":true,"build_number":8,"aws_project_key":"proj-01j5xyzabc123"}`)

	publishing, err := PublishingOutbox(3, body)
	if err != nil {
		t.Fatalf("PublishingOutbox(V3) error = %v", err)
	}
	if publishing.Headers[HeaderVersion] != int32(3) || publishing.MessageId != "event-1" || publishing.CorrelationId != "req-1" {
		t.Fatalf("V3 envelope = %+v", publishing)
	}
	var decoded map[string]any
	if err := json.Unmarshal(publishing.Body, &decoded); err != nil {
		t.Fatal(err)
	}
	if decoded["build_number"] != float64(8) || decoded["aws_project_key"] != "proj-01j5xyzabc123" {
		t.Fatalf("published metadata = %#v", decoded)
	}
}

func TestPublishingOutboxV3RejectsMissingOrMalformedDeploymentMetadata(t *testing.T) {
	valid := `{"version":3,"event_id":"event-1","deployment_id":"dep-1","project_id":"proj-01J5XYZABC123","installation_id":12,"repository_id":34,"clone_url":"https://github.com/acme/web.git","commit_sha":"0123456789abcdef0123456789abcdef01234567","trigger":"manual","generation":7,"retry_count":0,"correlation_id":"req-1","configuration":{"executable":"npm","args":["run","build"],"working_dir":".","scanner_policy_version":"v1"},"dockerfile":false,"build_number":8,"aws_project_key":"proj-01j5xyzabc123"}`
	for _, tc := range []struct {
		name string
		body string
	}{
		{"missing build number", `{"version":3,"event_id":"event-1","deployment_id":"dep-1","project_id":"proj-01J5XYZABC123","installation_id":12,"repository_id":34,"clone_url":"https://github.com/acme/web.git","commit_sha":"0123456789abcdef0123456789abcdef01234567","trigger":"manual","generation":7,"retry_count":0,"correlation_id":"req-1","configuration":{"executable":"npm","args":["run","build"],"working_dir":".","scanner_policy_version":"v1"},"dockerfile":false,"aws_project_key":"proj-01j5xyzabc123"}`},
		{"invalid project key", `{"version":3,"event_id":"event-1","deployment_id":"dep-1","project_id":"proj-01J5XYZABC123","installation_id":12,"repository_id":34,"clone_url":"https://github.com/acme/web.git","commit_sha":"0123456789abcdef0123456789abcdef01234567","trigger":"manual","generation":7,"retry_count":0,"correlation_id":"req-1","configuration":{"executable":"npm","args":["run","build"],"working_dir":".","scanner_policy_version":"v1"},"dockerfile":false,"build_number":8,"aws_project_key":"../unsafe"}`},
		{"unknown field", `{"version":3,"event_id":"event-1","deployment_id":"dep-1","project_id":"proj-01J5XYZABC123","installation_id":12,"repository_id":34,"clone_url":"https://github.com/acme/web.git","commit_sha":"0123456789abcdef0123456789abcdef01234567","trigger":"manual","generation":7,"retry_count":0,"correlation_id":"req-1","configuration":{"executable":"npm","args":["run","build"],"working_dir":".","scanner_policy_version":"v1"},"dockerfile":false,"build_number":8,"aws_project_key":"proj-01j5xyzabc123","surprise":true}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := PublishingOutbox(3, []byte(tc.body)); err == nil {
				t.Fatalf("PublishingOutbox(%s) unexpectedly succeeded", tc.name)
			}
		})
	}
	if _, err := PublishingOutbox(3, []byte(valid)); err != nil {
		t.Fatalf("valid V3 outbox rejected: %v", err)
	}
}
