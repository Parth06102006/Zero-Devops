package pgsql

import (
	"testing"

	"Zero_Devops/server/internal/domain"
)

func TestStatusIdentityMatchesStoredDeployment(t *testing.T) {
	deployment := domain.Deployment{ProjectID: "12345678-ABCD-4DEF-8000-000000000001", BuildNumber: 17, DesiredRevisionGeneration: 4}
	valid := domain.ApplyStatusParams{ProjectKey: "12345678-abcd-4def-8000-000000000001", BuildNumber: 17, Generation: 4}
	if !statusIdentityMatches(valid, deployment) {
		t.Fatal("matching V3 status identity was rejected")
	}
	if !statusIdentityMatches(domain.ApplyStatusParams{}, deployment) {
		t.Fatal("legacy status without identity metadata was rejected")
	}
	for _, invalid := range []domain.ApplyStatusParams{
		{ProjectKey: valid.ProjectKey, BuildNumber: valid.BuildNumber},
		{ProjectKey: "other-project", BuildNumber: valid.BuildNumber, Generation: valid.Generation},
		{ProjectKey: valid.ProjectKey, BuildNumber: valid.BuildNumber + 1, Generation: valid.Generation},
		{ProjectKey: valid.ProjectKey, BuildNumber: valid.BuildNumber, Generation: valid.Generation + 1},
	} {
		if statusIdentityMatches(invalid, deployment) {
			t.Errorf("mismatched status identity accepted: %+v", invalid)
		}
	}
}
