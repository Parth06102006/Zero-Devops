package awsdeployment

import (
	"context"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

func TestAWSModeEndpointAndRoleIdentityFailClosed(t *testing.T) {
	for _, endpoint := range []string{"http://localhost:4566", "https://127.0.0.1:4566"} {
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

func TestDeploymentProfileRequiresConfiguredRole(t *testing.T) {
	const account = "123456789012"
	role, err := deploymentRoleName(account, "arn:aws:iam::123456789012:role/ci/deployer")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		caller string
		want   bool
	}{
		{"arn:aws:sts::123456789012:assumed-role/deployer/session", true},
		{"arn:aws:sts::123456789012:assumed-role/deployer-other/session", false},
		{"arn:aws:sts::999999999999:assumed-role/deployer/session", false},
		{"arn:aws:iam::123456789012:user/deployer", false},
		{"arn:aws:sts::123456789012:assumed-role/deployer/", false},
	} {
		caller := &sts.GetCallerIdentityOutput{Account: aws.String(account), Arn: aws.String(tc.caller)}
		if got := matchesDeploymentRole(caller, account, role); got != tc.want {
			t.Errorf("matchesDeploymentRole(%q) = %t, want %t", tc.caller, got, tc.want)
		}
	}
}
