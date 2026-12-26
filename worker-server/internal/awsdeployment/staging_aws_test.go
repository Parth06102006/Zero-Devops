package awsdeployment_test

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/artifacts"
	"Zero_Devops/worker_server/internal/awsdeployment/artifact"
	awssite "Zero_Devops/worker_server/internal/awsdeployment/awsservice/s3"
	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/store/dynamodb"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsconfig "github.com/aws/aws-sdk-go-v2/config"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

func stagingValue(t *testing.T, name string) string {
	t.Helper()
	value := strings.TrimSpace(os.Getenv(name))
	if value == "" {
		t.Fatalf("%s is required for this staging test", name)
	}
	return value
}

func stagingAWS(ctx context.Context, t *testing.T, gate string) (aws.Config, string) {
	t.Helper()
	if os.Getenv(gate) != "true" {
		t.Skipf("set %s=true to test the allocated AWS sandbox", gate)
	}
	account := stagingValue(t, "AWS_ACCOUNT_ID")
	region := stagingValue(t, "AWS_REGION")
	// Disable shared-config and environment endpoint overrides for live AWS tests.
	t.Setenv("AWS_IGNORE_CONFIGURED_ENDPOINT_URLS", "true")
	cfg, err := awsconfig.LoadDefaultConfig(ctx, awsconfig.WithRegion(region))
	if err != nil {
		t.Fatal(err)
	}
	caller, err := sts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		t.Fatal(err)
	}
	if aws.ToString(caller.Account) != account {
		t.Fatal("AWS caller account does not match the test inventory")
	}
	return cfg, account
}

func TestAWSStagingPreflight(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cfg, account := stagingAWS(ctx, t, "RUN_AWS_STAGING_PREFLIGHT")

	t.Run("S3", func(t *testing.T) {
		client := s3.NewFromConfig(cfg)
		for _, key := range []string{"AWS_ARTIFACT_BUCKET", "AWS_SITE_BUCKET"} {
			bucket := stagingValue(t, key)
			out, err := client.HeadBucket(ctx, &s3.HeadBucketInput{Bucket: aws.String(bucket), ExpectedBucketOwner: aws.String(account)})
			if err != nil {
				t.Fatal(err)
			}
			if aws.ToString(out.BucketRegion) != cfg.Region {
				t.Fatalf("%s is outside the expected region", key)
			}
		}
	})
	t.Run("DynamoDB", func(t *testing.T) {
		_, err := dynamodb.New(ctx, dynamodb.Config{
			AccountID: account, Region: cfg.Region, Table: stagingValue(t, "AWS_DYNAMODB_TABLE"),
			Namespace: stagingValue(t, "AWS_DEPLOY_NAMESPACE"),
		}, cfg)
		if err != nil {
			t.Fatal(err)
		}
	})
	t.Run("ECR", func(t *testing.T) {
		name := stagingValue(t, "AWS_TEST_ECR_REPOSITORY")
		out, err := ecr.NewFromConfig(cfg).DescribeRepositories(ctx, &ecr.DescribeRepositoriesInput{
			RegistryId: aws.String(account), RepositoryNames: []string{name},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Repositories) != 1 || aws.ToString(out.Repositories[0].RepositoryName) != name {
			t.Fatal("expected exactly the configured staging repository")
		}
		if out.Repositories[0].ImageTagMutability != "IMMUTABLE" {
			t.Fatal("staging ECR repository tags are mutable")
		}
	})
	t.Run("ECS", func(t *testing.T) {
		cluster := stagingValue(t, "AWS_ECS_CLUSTER_ARN")
		out, err := ecs.NewFromConfig(cfg).DescribeClusters(ctx, &ecs.DescribeClustersInput{Clusters: []string{cluster}})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Clusters) != 1 || aws.ToString(out.Clusters[0].ClusterArn) != cluster || aws.ToString(out.Clusters[0].Status) != "ACTIVE" {
			t.Fatal("configured staging ECS cluster is not active")
		}
	})
	t.Run("ALB", func(t *testing.T) {
		listener := stagingValue(t, "AWS_ALB_LISTENER_ARN")
		out, err := elasticloadbalancingv2.NewFromConfig(cfg).DescribeListeners(ctx, &elasticloadbalancingv2.DescribeListenersInput{
			ListenerArns: []string{listener},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Listeners) != 1 || aws.ToString(out.Listeners[0].ListenerArn) != listener {
			t.Fatal("configured staging ALB listener was not returned")
		}
	})
	t.Run("CloudFront", func(t *testing.T) {
		id := stagingValue(t, "AWS_TEST_CLOUDFRONT_DISTRIBUTION")
		out, err := cloudfront.NewFromConfig(cfg).GetDistribution(ctx, &cloudfront.GetDistributionInput{Id: aws.String(id)})
		if err != nil {
			t.Fatal(err)
		}
		d := out.Distribution
		if d == nil || aws.ToString(d.ARN) != "arn:aws:cloudfront::"+account+":distribution/"+id ||
			aws.ToString(d.Status) != "Deployed" || d.DistributionConfig == nil || !aws.ToBool(d.DistributionConfig.Enabled) {
			t.Fatal("configured staging distribution is not enabled and deployed in the expected account")
		}
	})
}

func TestAWSStagingArtifactAndLock(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cfg, account := stagingAWS(ctx, t, "RUN_AWS_STAGING_WRITES")
	project := fmt.Sprintf("ci-app-it-%x", time.Now().UnixNano())
	namespace := stagingValue(t, "AWS_DEPLOY_NAMESPACE")
	table := stagingValue(t, "AWS_DYNAMODB_TABLE")
	artifactBucket := stagingValue(t, "AWS_ARTIFACT_BUCKET")
	siteBucket := stagingValue(t, "AWS_SITE_BUCKET")

	t.Run("artifact", func(t *testing.T) {
		const buildNumber = 1
		const fixture = "<h1>staging artifact</h1>"
		site := t.TempDir()
		if err := os.WriteFile(filepath.Join(site, "index.html"), []byte(fixture), 0o600); err != nil {
			t.Fatal(err)
		}
		client := s3.NewFromConfig(cfg)
		store, err := awssite.New(ctx, awssite.Config{
			AccountID: account, Region: cfg.Region, ArtifactBucket: artifactBucket, ArtifactPrefix: "artifacts",
			SiteBucket: siteBucket, SitePrefix: stagingValue(t, "AWS_SITE_PREFIX"),
			Limits: artifact.Limits{ArchiveBytes: 1 << 20, ExpandedBytes: 1 << 20, Entries: 10},
		}, cfg)
		if err != nil {
			t.Fatal(err)
		}
		publisher := artifacts.NewStaticPublisher(client, artifactBucket)
		key, _, err := publisher.Publish(ctx, project, buildNumber, site)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			head, err := client.HeadObject(cleanup, &s3.HeadObjectInput{
				Bucket: aws.String(artifactBucket), Key: aws.String(key), ExpectedBucketOwner: aws.String(account),
			})
			if err != nil {
				t.Errorf("read version for cleanup of %q: %v", key, err)
				return
			}
			if _, err := client.DeleteObject(cleanup, &s3.DeleteObjectInput{
				Bucket: aws.String(artifactBucket), Key: aws.String(key), VersionId: head.VersionId, ExpectedBucketOwner: aws.String(account),
			}); err != nil {
				t.Errorf("clean up artifact %q: %v", key, err)
			}
		})
		dir, cleanup, err := store.Resolve(ctx, project, key)
		if err != nil {
			t.Fatal(err)
		}
		defer func() {
			if err := cleanup(); err != nil {
				t.Error(err)
			}
		}()
		if err := artifact.ValidateBuild(ctx, dir, buildNumber); err != nil {
			t.Fatal(err)
		}
		data, err := os.ReadFile(filepath.Join(dir, "index.html"))
		if err != nil || string(data) != fixture {
			t.Fatalf("resolved artifact did not contain the staged fixture: %v", err)
		}
	})

	t.Run("project lock", func(t *testing.T) {
		params := dynamodb.Config{AccountID: account, Region: cfg.Region, Table: table, Namespace: namespace}
		first, err := dynamodb.New(ctx, params, cfg)
		if err != nil {
			t.Fatal(err)
		}
		second, err := dynamodb.New(ctx, params, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if err := first.Lock(ctx, project); err != nil {
			t.Fatal(err)
		}
		defer func() {
			cleanup, stop := context.WithTimeout(context.Background(), 15*time.Second)
			defer stop()
			if err := first.Unlock(cleanup, project); err != nil {
				t.Errorf("release staging lock for %s: %v", project, err)
			}
		}()
		err = second.Lock(ctx, project)
		if err == nil {
			_ = second.Unlock(ctx, project)
			t.Fatal("a second worker acquired the same live DynamoDB lock")
		}
		if !errors.Is(err, domain.ErrLocked) {
			t.Fatalf("second lock = %v, want project already locked", err)
		}
	})
}
