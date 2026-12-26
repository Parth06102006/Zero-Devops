package awsdeployment

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials/stscreds"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

// AssumeDeploymentRole replaces the publisher identity with refreshable
// temporary credentials scoped to the explicitly configured deployment role.
func AssumeDeploymentRole(ctx context.Context, base aws.Config, accountID, roleARN string) (aws.Config, error) {
	if _, err := deploymentRoleName(accountID, roleARN); err != nil {
		return aws.Config{}, err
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

// LoadDeploymentProfile uses a named profile only if STS identifies it as the approved deployment role.
func LoadDeploymentProfile(ctx context.Context, base aws.Config, accountID, roleARN, profile string) (aws.Config, error) {
	roleName, err := deploymentRoleName(accountID, roleARN)
	if err != nil {
		return aws.Config{}, err
	}
	profileConfig, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(base.Region), awsconfig.WithSharedConfigProfile(profile))
	if err != nil {
		return aws.Config{}, fmt.Errorf("load deployment profile: %w", err)
	}
	base.Credentials = profileConfig.Credentials
	caller, err := sts.NewFromConfig(base).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return aws.Config{}, fmt.Errorf("verify deployment profile: %w", err)
	}
	if !matchesDeploymentRole(caller, accountID, roleName) {
		return aws.Config{}, errors.New("deployment profile does not authenticate as the approved role")
	}
	return base, nil
}

func deploymentRoleName(accountID, roleARN string) (string, error) {
	id, err := arn.Parse(roleARN)
	if err != nil || id.Partition != "aws" || id.Service != "iam" || id.AccountID != accountID || id.Region != "" ||
		!strings.HasPrefix(id.Resource, "role/") || strings.HasSuffix(id.Resource, "/") {
		return "", errors.New("deployment role ARN is outside the approved account")
	}
	return path.Base(id.Resource), nil
}

func matchesDeploymentRole(caller *sts.GetCallerIdentityOutput, accountID, roleName string) bool {
	if caller == nil || aws.ToString(caller.Account) != accountID {
		return false
	}
	id, err := arn.Parse(aws.ToString(caller.Arn))
	kind, rest, _ := strings.Cut(id.Resource, "/")
	name, session, ok := strings.Cut(rest, "/")
	return err == nil && id.Partition == "aws" && id.Service == "sts" && id.AccountID == accountID && id.Region == "" &&
		kind == "assumed-role" && name == roleName && ok && session != "" && !strings.Contains(session, "/")
}
