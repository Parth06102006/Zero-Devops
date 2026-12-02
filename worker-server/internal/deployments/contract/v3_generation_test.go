package contract

import "testing"

func TestBuildRequestV3RequiresPositiveGeneration(t *testing.T) {
	base := validRequest()
	base.Version = VersionV3
	dockerfile := false
	request := BuildRequestV3{
		BuildRequestV1: base,
		Dockerfile:     &dockerfile,
		BuildNumber:    1,
		AWSProjectKey:  "proj-abc",
	}
	if err := request.Validate(); err != nil {
		t.Fatalf("positive generation rejected: %v", err)
	}
	request.Generation = 0
	if err := request.Validate(); err == nil {
		t.Fatal("V3 accepted generation zero")
	}
}
