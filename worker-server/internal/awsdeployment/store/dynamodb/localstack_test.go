package dynamodb

import (
	"context"
	"fmt"
	"os"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"

	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/credentials"
)

func TestLocalStackDynamoDBReleaseStateAndProjectLock(t *testing.T) {
	endpoint := os.Getenv("AWS_EMULATOR_ENDPOINT")
	if endpoint == "" {
		t.Skip("set AWS_EMULATOR_ENDPOINT to run LocalStack integration test")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion("us-east-1"), awsconfig.WithCredentialsProvider(credentials.NewStaticCredentialsProvider("test", "test", "")))
	if err != nil {
		t.Fatal(err)
	}
	project := fmt.Sprintf("it-%x", time.Now().UnixNano())
	store, err := New(ctx, Config{AccountID: "000000000000", Region: "us-east-1", Table: "zero-devops-releases", Namespace: "integration", EndpointURL: endpoint}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Lock(ctx, project); err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := store.Unlock(context.Background(), project); err != nil {
			t.Errorf("Unlock(): %v", err)
		}
	}()
	release := domain.Release{DeploymentID: "integration-" + project, Project: project, Version: 1, Generation: 1, Type: domain.Static, Status: domain.StatusPending, ArtifactKey: "artifacts/" + project + "/sha256-" + "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa" + ".tar.gz"}
	if err := store.Save(ctx, release); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetAttempt(ctx, project, 1)
	if err != nil || got.DeploymentID != release.DeploymentID || got.ArtifactKey != release.ArtifactKey {
		t.Fatalf("GetAttempt() = %+v, %v", got, err)
	}
	contender, err := New(ctx, Config{AccountID: "000000000000", Region: "us-east-1", Table: "zero-devops-releases", Namespace: "integration", EndpointURL: endpoint}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if err := contender.Lock(ctx, project); err == nil {
		t.Fatal("DynamoDB project lock allowed a second worker owner")
	}
}
