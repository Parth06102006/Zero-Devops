package awsdeployment

import (
	"context"

	"Zero_Devops/worker_server/internal/awsdeployment/deployservice"
	"Zero_Devops/worker_server/internal/awsdeployment/domain"
)

// StaticDeployer adapts static release operations to the coordinator.
type StaticDeployer struct {
	Dependencies deployservice.StaticDependencies
}

// DeployStatic deploys a static archive for the requested project.
func (d *StaticDeployer) DeployStatic(ctx context.Context, request domain.DeployRequest) (domain.Release, error) {
	return deployservice.DeployStatic(ctx, request, d.Dependencies)
}

// DynamicDeployer adapts dynamic release operations to the coordinator.
type DynamicDeployer struct {
	Dependencies deployservice.DynamicDependencies
}

// DeployDynamic deploys a container image for the requested project.
func (d *DynamicDeployer) DeployDynamic(ctx context.Context, request domain.DeployRequest) (domain.Release, error) {
	return deployservice.DeployDynamic(ctx, request, request.ImageDigest, d.Dependencies)
}
