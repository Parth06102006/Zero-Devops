package contract

import (
	"testing"

	amqp "github.com/rabbitmq/amqp091-go"
)

func TestValidateMetadataV3RequiresCompleteEnvelope(t *testing.T) {
	body := []byte(`{"version":3,"event_id":"event-1","deployment_id":"dep-1","project_id":"proj-01J5XYZABC123","installation_id":12,"repository_id":34,"clone_url":"https://github.com/acme/web.git","commit_sha":"0123456789abcdef0123456789abcdef01234567","trigger":"manual","generation":1,"retry_count":0,"correlation_id":"req-1","configuration":{"executable":"npm","args":["run","build"],"working_dir":".","scanner_policy_version":"v1"},"dockerfile":false,"build_number":8,"aws_project_key":"proj-01j5xyzabc123"}`)
	req, err := DecodeV3(body)
	if err != nil {
		t.Fatalf("DecodeV3() error = %v", err)
	}
	validHeaders := amqp.Table{HeaderVersion: int32(VersionV3)}
	for _, tc := range []struct {
		name          string
		messageID     string
		correlationID string
		headers       amqp.Table
	}{
		{"valid envelope", "event-1", "req-1", validHeaders},
		{"missing message id", "", "req-1", validHeaders},
		{"missing correlation id", "event-1", "", validHeaders},
		{"missing headers", "event-1", "req-1", nil},
		{"missing version header", "event-1", "req-1", amqp.Table{}},
		{"wrong version header", "event-1", "req-1", amqp.Table{HeaderVersion: int32(VersionV2)}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			err := ValidateMetadataV3(req, ContentTypeJSON, tc.messageID, tc.correlationID, tc.headers)
			if tc.name == "valid envelope" && err != nil {
				t.Fatalf("valid envelope rejected: %v", err)
			}
			if tc.name != "valid envelope" && err == nil {
				t.Fatal("incomplete or mismatched V3 envelope accepted")
			}
		})
	}
}
