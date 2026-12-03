package ecr

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

type fakeECRAPI struct {
	region           string
	repositories     []types.Repository
	images           []types.ImageDetail
	authorization    []types.AuthorizationData
	created          *awsecr.CreateRepositoryInput
	createErr        error
	describeErr      error
	describeImages   int
	lastImageRequest *awsecr.DescribeImagesInput
}

func (f *fakeECRAPI) Options() awsecr.Options { return awsecr.Options{Region: f.region} }
func (f *fakeECRAPI) DescribeRepositories(_ context.Context, _ *awsecr.DescribeRepositoriesInput, _ ...func(*awsecr.Options)) (*awsecr.DescribeRepositoriesOutput, error) {
	return &awsecr.DescribeRepositoriesOutput{Repositories: f.repositories}, f.describeErr
}
func (f *fakeECRAPI) CreateRepository(_ context.Context, input *awsecr.CreateRepositoryInput, _ ...func(*awsecr.Options)) (*awsecr.CreateRepositoryOutput, error) {
	f.created = input
	if f.createErr != nil {
		return nil, f.createErr
	}
	return &awsecr.CreateRepositoryOutput{Repository: &types.Repository{RegistryId: aws.String("123456789012"), RepositoryName: input.RepositoryName, RepositoryUri: aws.String("123456789012.dkr.ecr.us-east-1.amazonaws.com/apps/proj-abc"), RepositoryArn: aws.String("arn:aws:ecr:us-east-1:123456789012:repository/apps/proj-abc"), ImageTagMutability: types.ImageTagMutabilityImmutable}}, nil
}
func (f *fakeECRAPI) GetAuthorizationToken(context.Context, *awsecr.GetAuthorizationTokenInput, ...func(*awsecr.Options)) (*awsecr.GetAuthorizationTokenOutput, error) {
	return &awsecr.GetAuthorizationTokenOutput{AuthorizationData: f.authorization}, nil
}
func (f *fakeECRAPI) DescribeImages(_ context.Context, input *awsecr.DescribeImagesInput, _ ...func(*awsecr.Options)) (*awsecr.DescribeImagesOutput, error) {
	f.describeImages++
	f.lastImageRequest = input
	return &awsecr.DescribeImagesOutput{ImageDetails: f.images}, nil
}

type fakeSTS struct {
	account string
	arn     string
	err     error
}

func (f fakeSTS) GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error) {
	if f.err != nil {
		return nil, f.err
	}
	return &sts.GetCallerIdentityOutput{Account: aws.String(f.account), Arn: aws.String(f.arn), UserId: aws.String("AIDATEST")}, nil
}

func validConfig() Config {
	return Config{AccountID: "123456789012", Region: "us-east-1", RepositoryPrefix: "apps"}
}

func validRegistry(t *testing.T, client *fakeECRAPI) *Registry {
	t.Helper()
	client.region = "us-east-1"
	registry, err := NewWithClients(context.Background(), validConfig(), client, fakeSTS{account: "123456789012", arn: "arn:aws:sts::123456789012:assumed-role/worker/session"})
	if err != nil {
		t.Fatal(err)
	}
	return registry
}

func TestEmulatorEndpointRequiresExplicitTrustedHostAndRootPath(t *testing.T) {
	client := &fakeECRAPI{region: "us-east-1"}
	identity := fakeSTS{account: "123456789012", arn: "arn:aws:sts::123456789012:assumed-role/worker/session"}
	cfg := validConfig()
	cfg.EndpointURL = "http://localhost:4566"
	if _, err := NewWithClients(context.Background(), cfg, client, identity); err == nil {
		t.Fatal("emulator endpoint silently fell back to the public ECR registry")
	}
	cfg.RegistryHost = "localhost:4566"
	cfg.EndpointURL = "http://localhost:4566/untrusted"
	if _, err := NewWithClients(context.Background(), cfg, client, identity); err == nil {
		t.Fatal("emulator endpoint accepted a path that could redirect signed requests")
	}
	cfg.EndpointURL = "https://aws.example"
	if _, err := NewWithClients(context.Background(), cfg, client, identity); err == nil {
		t.Fatal("remote AWS endpoint was accepted as a local emulator")
	}
}

func TestEnsureRepositoryCreatesImmutableProjectRepository(t *testing.T) {
	client := &fakeECRAPI{}
	registry := validRegistry(t, client)
	got, err := registry.EnsureRepository(context.Background(), "proj-abc")
	if err != nil {
		t.Fatal(err)
	}
	if got != "123456789012.dkr.ecr.us-east-1.amazonaws.com/apps/proj-abc" || client.created == nil || client.created.ImageTagMutability != types.ImageTagMutabilityImmutable {
		t.Fatalf("EnsureRepository()=%q CreateRepository=%+v", got, client.created)
	}
}

func TestEnsureRepositoryRejectsMutableOrForeignRepository(t *testing.T) {
	for name, repository := range map[string]types.Repository{
		"mutable":         {RegistryId: aws.String("123456789012"), RepositoryName: aws.String("apps/proj-abc"), RepositoryUri: aws.String("123456789012.dkr.ecr.us-east-1.amazonaws.com/apps/proj-abc"), RepositoryArn: aws.String("arn:aws:ecr:us-east-1:123456789012:repository/apps/proj-abc"), ImageTagMutability: types.ImageTagMutabilityMutable},
		"foreign account": {RegistryId: aws.String("999999999999"), RepositoryName: aws.String("apps/proj-abc"), RepositoryUri: aws.String("123456789012.dkr.ecr.us-east-1.amazonaws.com/apps/proj-abc"), RepositoryArn: aws.String("arn:aws:ecr:us-east-1:123456789012:repository/apps/proj-abc"), ImageTagMutability: types.ImageTagMutabilityImmutable},
	} {
		t.Run(name, func(t *testing.T) {
			client := &fakeECRAPI{repositories: []types.Repository{repository}}
			registry := validRegistry(t, client)
			if _, err := registry.EnsureRepository(context.Background(), "proj-abc"); err == nil {
				t.Fatal("EnsureRepository accepted untrusted repository")
			}
		})
	}
}

func TestAuthorizationDecodesScopedECRToken(t *testing.T) {
	token := base64.StdEncoding.EncodeToString([]byte("AWS:temporary-password"))
	client := &fakeECRAPI{authorization: []types.AuthorizationData{{AuthorizationToken: aws.String(token), ProxyEndpoint: aws.String("https://123456789012.dkr.ecr.us-east-1.amazonaws.com")}}}
	registry := validRegistry(t, client)
	username, password, err := registry.Authorization(context.Background(), "123456789012.dkr.ecr.us-east-1.amazonaws.com")
	if err != nil || username != "AWS" || password != "temporary-password" {
		t.Fatalf("Authorization() = %q, %q, %v", username, password, err)
	}
}

func TestImageDigestChecksExactRepositoryAndTag(t *testing.T) {
	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	client := &fakeECRAPI{images: []types.ImageDetail{{RegistryId: aws.String("123456789012"), RepositoryName: aws.String("apps/proj-abc"), ImageDigest: aws.String(digest), ImageTags: []string{"deploy-1"}, ImageStatus: types.ImageStatusActive}}}
	registry := validRegistry(t, client)
	got, err := registry.ImageDigest(context.Background(), "123456789012.dkr.ecr.us-east-1.amazonaws.com/apps/proj-abc", "deploy-1")
	if err != nil || got != digest {
		t.Fatalf("ImageDigest() = %q, %v", got, err)
	}
}

func TestImageExistsUsesOnlyTrustedRepositoryAndDigest(t *testing.T) {
	digest := "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
	client := &fakeECRAPI{images: []types.ImageDetail{{RegistryId: aws.String("123456789012"), RepositoryName: aws.String("apps/proj-abc"), ImageDigest: aws.String(digest), ImageStatus: types.ImageStatusActive}}}
	registry := validRegistry(t, client)
	uri, err := registry.EnsureRepo(context.Background(), "proj-abc")
	if err != nil {
		t.Fatal(err)
	}
	found, err := registry.ImageExists(context.Background(), uri, digest)
	if err != nil || !found || client.describeImages != 1 || aws.ToString(client.lastImageRequest.ImageIds[0].ImageDigest) != digest {
		t.Fatalf("ImageExists() = %v, %v, request=%+v", found, err, client.lastImageRequest)
	}
	if _, err := registry.ImageExists(context.Background(), "evil.example.com/apps/proj-abc", digest); err == nil || client.describeImages != 1 {
		t.Fatal("ImageExists made an AWS call for a foreign repository")
	}
}

func TestRegistryConstructionRejectsUnexpectedCaller(t *testing.T) {
	client := &fakeECRAPI{region: "us-east-1"}
	if _, err := NewWithClients(context.Background(), validConfig(), client, fakeSTS{account: "999999999999", arn: "arn:aws:sts::999999999999:assumed-role/worker/session"}); err == nil {
		t.Fatal("NewWithClients accepted an unexpected AWS account")
	}
	if _, err := NewWithClients(context.Background(), validConfig(), client, fakeSTS{account: "123456789012", arn: "arn:aws:sts::123456789012:assumed-role/worker/session", err: errors.New("STS unavailable")}); err == nil {
		t.Fatal("NewWithClients ignored STS failure")
	}
}
