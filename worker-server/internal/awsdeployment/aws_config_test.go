package awsdeployment

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
)

func TestAWSModeEndpointAndRoleIdentityFailClosed(t *testing.T) {
	for _, endpoint := range []string{"http://localhost:4566", "http://localstack:4566"} {
		if !validAWSEndpoint(endpoint) {
			t.Errorf("valid endpoint %q rejected", endpoint)
		}
	}
	for _, endpoint := range []string{"", "file:///tmp", "https://aws.example", "http://user:pass@localhost:4566", "http://localhost:4566/path", "http://localhost:4566?redirect=1"} {
		if endpoint != "" && validAWSEndpoint(endpoint) {
			t.Errorf("invalid endpoint %q accepted", endpoint)
		}
	}
	if _, err := AssumeDeploymentRole(context.Background(), aws.Config{}, "123456789012", "arn:aws:iam::999999999999:role/deployer"); err == nil {
		t.Fatal("AssumeDeploymentRole accepted a role in an unexpected account")
	}
}
