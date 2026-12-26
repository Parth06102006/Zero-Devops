package pgsql

import (
	"testing"

	"Zero_Devops/server/internal/domain"
)

func TestDeploymentStatusTransitions(t *testing.T) {
	for _, transition := range []struct {
		current domain.DeploymentStatus
		next    domain.DeploymentStatus
		want    bool
	}{
		{domain.DeploymentStatusPending, domain.DeploymentStatusBuilding, true},
		{domain.DeploymentStatusBuilding, domain.DeploymentStatusDeploying, true},
		{domain.DeploymentStatusDeploying, domain.DeploymentStatusSuccess, true},
		{domain.DeploymentStatusSuccess, domain.DeploymentStatusSuccess, true},
		{domain.DeploymentStatusRolledBack, domain.DeploymentStatusRolledBack, true},
		{domain.DeploymentStatusSuccess, domain.DeploymentStatusBuilding, false},
		{domain.DeploymentStatusRolledBack, domain.DeploymentStatusSuccess, false},
	} {
		if got := canTransitionDeploymentStatus(transition.current, transition.next); got != transition.want {
			t.Errorf("transition %q -> %q = %v, want %v", transition.current, transition.next, got, transition.want)
		}
	}
}
