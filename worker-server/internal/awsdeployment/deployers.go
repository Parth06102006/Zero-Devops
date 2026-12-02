package awsdeployment

import (
	"context"

	"Zero_Devops/worker_server/internal/awsdeployment/deployservice"
	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

type StaticDeployer struct {
	Dependencies deployservice.StaticDependencies
}

func (d *StaticDeployer) DeployStatic(ctx context.Context, request domain.DeployRequest) (domain.Release, error) {
	return deployservice.DeployStatic(ctx, request, d.Dependencies)
}

type DynamicDeployer struct {
	Dependencies deployservice.DynamicDependencies
}

func (d *DynamicDeployer) DeployDynamic(ctx context.Context, request domain.DeployRequest) (domain.Release, error) {
	return deployservice.DeployDynamic(ctx, request, request.ImageDigest, d.Dependencies)
}
