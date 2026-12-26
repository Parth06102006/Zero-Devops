package awsdeployment_test

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/httpcheck"
	"Zero_Devops/worker_server/internal/awsdeployment/routing"
	"Zero_Devops/worker_server/internal/awsdeployment/store/dynamodb"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	ecrtypes "github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/s3"
)

type stagingBuild struct {
	ID         string `json:"id"`
	Project    string `json:"project_id"`
	Commit     string `json:"commit_sha"`
	Status     string `json:"status"`
	Version    int    `json:"build_number"`
	Generation int64  `json:"desired_revision_generation"`
	OutputURL  string `json:"output_url"`
}

var pinnedSHA = regexp.MustCompile(`^[a-f0-9]{40}$`)

func TestAWSStagingDeploymentPipeline(t *testing.T) {
	setup, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	cfg, account := stagingAWS(setup, t, "RUN_AWS_STAGING_PIPELINE")
	base, err := url.Parse(stagingValue(t, "AWS_TEST_SERVER_URL"))
	if err != nil || base == nil || base.Hostname() == "" || base.User != nil || base.RawQuery != "" || base.Fragment != "" {
		t.Fatal("invalid AWS_TEST_SERVER_URL")
	}
	if base.Scheme != "https" && (base.Scheme != "http" || base.Hostname() != "127.0.0.1" && base.Hostname() != "localhost") {
		t.Fatal("staging server must use HTTPS or loopback HTTP")
	}
	auth := stagingValue(t, "AWS_TEST_ACCESS_TOKEN")
	namespace := stagingValue(t, "AWS_DEPLOY_NAMESPACE")
	cluster := stagingValue(t, "AWS_ECS_CLUSTER_ARN")
	repositoryPrefix := stagingValue(t, "AWS_ECR_REPOSITORY_PREFIX")
	bucket := stagingValue(t, "AWS_ARTIFACT_BUCKET")
	fixtures := []struct {
		name, project, good, bad, endpoint string
	}{
		{"static", stagingValue(t, "AWS_TEST_STATIC_PROJECT"), stagingValue(t, "AWS_TEST_STATIC_SHA"),
			strings.TrimSpace(os.Getenv("AWS_TEST_STATIC_BAD_SHA")), stagingValue(t, "AWS_TEST_STATIC_URL")},
		{"dynamic", stagingValue(t, "AWS_TEST_DYNAMIC_PROJECT"), stagingValue(t, "AWS_TEST_DYNAMIC_SHA"),
			stagingValue(t, "AWS_TEST_DYNAMIC_BAD_SHA"), stagingValue(t, "AWS_TEST_DYNAMIC_URL")},
	}
	if fixtures[0].project == fixtures[1].project {
		t.Fatal("static and dynamic tests must use different staging projects")
	}
	for _, fixture := range fixtures {
		if routing.ValidateProject(fixture.project) != nil || !pinnedSHA.MatchString(fixture.good) ||
			(fixture.bad != "" && !pinnedSHA.MatchString(fixture.bad)) || fixture.good == fixture.bad {
			t.Fatalf("%s fixture requires a valid project and distinct, pinned fixture commit SHAs", fixture.name)
		}
	}
	store, err := dynamodb.New(setup, dynamodb.Config{
		AccountID: account, Region: cfg.Region, Table: stagingValue(t, "AWS_DYNAMODB_TABLE"), Namespace: namespace,
	}, cfg)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}

	for _, fixture := range fixtures {
		t.Run(fixture.name, func(t *testing.T) {
			ctx, stop := context.WithTimeout(t.Context(), 35*time.Minute)
			defer stop()
			good := runStagingBuild(ctx, t, client, base, auth, fixture.project, fixture.good, "success")
			if good.OutputURL != fixture.endpoint {
				t.Fatal("successful deployment did not use its approved staging endpoint")
			}
			release, err := store.GetAttempt(ctx, fixture.project, good.Version)
			if err != nil || release.DeploymentID != good.ID || release.Generation != good.Generation ||
				release.Status != domain.StatusLive || string(release.Type) != fixture.name {
				t.Fatalf("live release snapshot does not match build %s: %v", good.ID, err)
			}
			checkStagingVersion(ctx, t, client, fixture.name, fixture.endpoint, good.Version)

			if fixture.name == "static" {
				if _, err := s3.NewFromConfig(cfg).HeadObject(ctx, &s3.HeadObjectInput{
					Bucket: aws.String(bucket), Key: aws.String(release.ArtifactKey), ExpectedBucketOwner: aws.String(account),
				}); err != nil {
					t.Fatal(err)
				}
			} else {
				repository := repositoryPrefix + "/" + fixture.project
				out, err := ecr.NewFromConfig(cfg).DescribeImages(ctx, &ecr.DescribeImagesInput{
					RegistryId: aws.String(account), RepositoryName: aws.String(repository),
					ImageIds: []ecrtypes.ImageIdentifier{{ImageDigest: aws.String(release.Digest)}},
				})
				if err != nil || len(out.ImageDetails) != 1 || aws.ToString(out.ImageDetails[0].ImageDigest) != release.Digest {
					t.Fatalf("expected immutable ECR image for build %s: %v", good.ID, err)
				}
				assertStagingECSRevision(ctx, t, cfg, cluster, namespace+"-"+fixture.project, release.Revision, release.Digest)
			}

			if fixture.bad == "" {
				return
			}
			bad := runStagingBuild(ctx, t, client, base, auth, fixture.project, fixture.bad, "rolled_back")
			attempt, err := store.GetAttempt(ctx, fixture.project, bad.Version)
			if err != nil || attempt.DeploymentID != bad.ID || attempt.Status != domain.StatusRolledback {
				t.Fatalf("rollback snapshot does not match build %s: %v", bad.ID, err)
			}
			live, err := store.LatestLive(ctx, fixture.project)
			if err != nil || live.DeploymentID != good.ID {
				t.Fatalf("rollback did not preserve the known good release: %v", err)
			}
			checkStagingVersion(ctx, t, client, fixture.name, fixture.endpoint, good.Version)
			if fixture.name == "dynamic" {
				assertStagingECSRevision(ctx, t, cfg, cluster, namespace+"-"+fixture.project, release.Revision, release.Digest)
			}
		})
	}
}

func runStagingBuild(ctx context.Context, t *testing.T, client *http.Client, base *url.URL, token, project, sha, want string) stagingBuild {
	t.Helper()
	var id [16]byte
	if _, err := rand.Read(id[:]); err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(map[string]string{"sha_or_ref": sha, "idempotency_key": hex.EncodeToString(id[:])})
	if err != nil {
		t.Fatal(err)
	}
	created := stagingBuildRequest(ctx, t, client, base, token, http.MethodPost, http.StatusCreated, string(body), "projects", project, "builds")
	if created.ID == "" || created.Project != project || created.Commit != sha || created.Version < 1 || created.Generation < 1 {
		t.Fatalf("server did not return the expected immutable build for project %s", project)
	}
	t.Logf("staging project %s, deployment %s, build %d", project, created.ID, created.Version)
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		got := stagingBuildRequest(ctx, t, client, base, token, http.MethodGet, http.StatusOK, "", "builds", created.ID)
		if got.ID != created.ID || got.Project != project || got.Version != created.Version || got.Generation != created.Generation || got.Commit != sha {
			t.Fatalf("build identity changed while polling %s", created.ID)
		}
		switch got.Status {
		case want:
			return got
		case "success", "failed", "canceled", "rolled_back":
			t.Fatalf("build %s ended with %s, want %s", created.ID, got.Status, want)
		}
		select {
		case <-ctx.Done():
			t.Fatalf("build %s was last seen in status %s: %v", created.ID, got.Status, ctx.Err())
		case <-ticker.C:
		}
	}
}

func stagingBuildRequest(ctx context.Context, t *testing.T, client *http.Client, base *url.URL, token, method string, status int,
	body string, route ...string,
) stagingBuild {
	t.Helper()
	req, err := http.NewRequestWithContext(ctx, method, base.JoinPath(route...).String(), strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if method == http.MethodPost {
		req.Header.Set("Origin", stagingValue(t, "AWS_TEST_FRONTEND_ORIGIN"))
	}
	req.AddCookie(&http.Cookie{Name: "access_token", Value: token})
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != status {
		t.Fatalf("%s %s returned %d, want %d", method, req.URL.Path, resp.StatusCode, status)
	}
	var payload struct {
		Data stagingBuild `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&payload); err != nil {
		t.Fatal(err)
	}
	return payload.Data
}

func checkStagingVersion(ctx context.Context, t *testing.T, client *http.Client, kind, endpoint string, version int) {
	t.Helper()
	var checker *httpcheck.Checker
	var err error
	if kind == "static" {
		checker, err = httpcheck.NewStatic(client, 15*time.Second)
	} else {
		checker, err = httpcheck.New(client, 15*time.Second)
		if err == nil {
			appURL, parseErr := url.Parse(endpoint)
			if parseErr != nil {
				t.Fatal(parseErr)
			}
			req, reqErr := http.NewRequestWithContext(ctx, http.MethodGet, appURL.JoinPath("healthz").String(), http.NoBody)
			if reqErr != nil {
				t.Fatal(reqErr)
			}
			resp, doErr := client.Do(req)
			if doErr != nil {
				t.Fatal(doErr)
			}
			_ = resp.Body.Close()
			if resp.StatusCode != http.StatusOK {
				t.Fatalf("ALB health endpoint returned %d", resp.StatusCode)
			}
		}
	}
	if err != nil {
		t.Fatal(err)
	}
	got, err := checker.Version(ctx, endpoint)
	if err != nil || got != strconv.Itoa(version) {
		t.Fatalf("%s endpoint version = %q, %v, want %d", kind, got, err, version)
	}
}

func assertStagingECSRevision(ctx context.Context, t *testing.T, cfg aws.Config, cluster, service, revision, digest string) {
	t.Helper()
	client := ecs.NewFromConfig(cfg)
	out, err := client.DescribeServices(ctx, &ecs.DescribeServicesInput{Cluster: aws.String(cluster), Services: []string{service}})
	if err != nil || len(out.Services) != 1 || revision == "" || aws.ToString(out.Services[0].TaskDefinition) != revision ||
		out.Services[0].RunningCount != out.Services[0].DesiredCount || out.Services[0].RunningCount < 1 {
		t.Fatalf("staging ECS service %s is not running its expected revision: %v", service, err)
	}
	task, err := client.DescribeTaskDefinition(ctx, &ecs.DescribeTaskDefinitionInput{TaskDefinition: aws.String(revision)})
	if err != nil || task.TaskDefinition == nil || len(task.TaskDefinition.ContainerDefinitions) != 1 ||
		digest == "" || !strings.HasSuffix(aws.ToString(task.TaskDefinition.ContainerDefinitions[0].Image), "@"+digest) {
		t.Fatalf("staging task revision does not use its expected image digest: %v", err)
	}
}
