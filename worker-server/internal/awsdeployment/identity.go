package awsdeployment

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// AssumeDeploymentRole replaces the publisher identity with refreshable
// temporary credentials scoped to the explicitly configured deployment role.
func AssumeDeploymentRole(ctx context.Context, base aws.Config, accountID, roleARN string) (aws.Config, error) {
	id, err := arn.Parse(roleARN)
	if err != nil || id.Partition != "aws" || id.Service != "iam" || id.AccountID != accountID || id.Region != "" || !strings.HasPrefix(id.Resource,
		"role/") || len(id.Resource) <= len("role/") {
		return aws.Config{}, errors.New("deployment role ARN is outside the approved account")
	}
	provider := stscreds.NewAssumeRoleProvider(sts.NewFromConfig(base), roleARN, func(options *stscreds.AssumeRoleOptions) {
		options.RoleSessionName = "zero-devops-worker-deploy"
	})
	base.Credentials = aws.NewCredentialsCache(provider)
	if _, err := base.Credentials.Retrieve(ctx); err != nil {
		return aws.Config{}, fmt.Errorf("assume deployment role: %w", err)
	}
	return base, nil
}
