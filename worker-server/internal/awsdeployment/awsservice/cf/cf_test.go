package cf

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	cloudfront "github.com/aws/aws-sdk-go-v2/service/cloudfront"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

const distributionID = "E123TEST"
const resourceARN = "arn:aws:cloudfront::123456789012:distribution/E123TEST"

func config() Config {
	return Config{AccountID: "123456789012", Namespace: "sandbox", Bindings: map[string]Binding{"my-app": {DistributionID: distributionID, Hostname: "d123.cloudfront.net", OriginDomain: "sandbox-sites.s3.us-east-1.amazonaws.com", OriginPath: "/sites/my-app"}}, PollInterval: time.Millisecond, Timeout: 25 * time.Millisecond}
}

type fakeIdentity struct{ account string }

func (f *fakeIdentity) GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error) {
	id := f.account
	if id == "" {
		id = "123456789012"
	}
	return &sts.GetCallerIdentityOutput{Account: aws.String(id), Arn: aws.String("arn:aws:sts::" + id + ":assumed-role/deployer/session")}, nil
}

type fakeCF struct {
	calls        []string
	distribution *types.Distribution
	tags         []types.Tag
	create       func(*cloudfront.CreateInvalidationInput) (*cloudfront.CreateInvalidationOutput, error)
	get          func(*cloudfront.GetInvalidationInput) (*cloudfront.GetInvalidationOutput, error)
}

func (f *fakeCF) GetDistribution(_ context.Context, in *cloudfront.GetDistributionInput, _ ...func(*cloudfront.Options)) (*cloudfront.GetDistributionOutput, error) {
	f.calls = append(f.calls, "distribution")
	if aws.ToString(in.Id) != distributionID {
		return nil, errors.New("bad distribution ID")
	}
	return &cloudfront.GetDistributionOutput{Distribution: f.distribution}, nil
}
func (f *fakeCF) ListTagsForResource(_ context.Context, in *cloudfront.ListTagsForResourceInput, _ ...func(*cloudfront.Options)) (*cloudfront.ListTagsForResourceOutput, error) {
	f.calls = append(f.calls, "tags")
	if aws.ToString(in.Resource) != resourceARN {
		return nil, errors.New("bad tag resource")
	}
	return &cloudfront.ListTagsForResourceOutput{Tags: &types.Tags{Items: f.tags}}, nil
}
func (f *fakeCF) CreateInvalidation(_ context.Context, in *cloudfront.CreateInvalidationInput, _ ...func(*cloudfront.Options)) (*cloudfront.CreateInvalidationOutput, error) {
	f.calls = append(f.calls, "create")
	return f.create(in)
}
func (f *fakeCF) GetInvalidation(_ context.Context, in *cloudfront.GetInvalidationInput, _ ...func(*cloudfront.Options)) (*cloudfront.GetInvalidationOutput, error) {
	f.calls = append(f.calls, "poll")
	return f.get(in)
}
func cdn(t *testing.T) (*CDN, *fakeCF) {
	t.Helper()
	f := &fakeCF{tags: []types.Tag{{Key: aws.String("deployer:project"), Value: aws.String("my-app")}, {Key: aws.String("deployer:namespace"), Value: aws.String("sandbox")}}, distribution: &types.Distribution{ARN: aws.String(resourceARN), Id: aws.String(distributionID), Status: aws.String("Deployed"), DomainName: aws.String("d123.cloudfront.net"), DistributionConfig: &types.DistributionConfig{Enabled: aws.Bool(true), DefaultRootObject: aws.String("index.html"), Origins: &types.Origins{Quantity: aws.Int32(1), Items: []types.Origin{{Id: aws.String("site"), DomainName: aws.String("sandbox-sites.s3.us-east-1.amazonaws.com"), OriginPath: aws.String("/sites/my-app"), OriginAccessControlId: aws.String("OAC123"), S3OriginConfig: &types.S3OriginConfig{OriginAccessIdentity: aws.String("")}}}}, DefaultCacheBehavior: &types.DefaultCacheBehavior{TargetOriginId: aws.String("site"), ViewerProtocolPolicy: types.ViewerProtocolPolicyRedirectToHttps}}}}
	c, err := newWithClients(context.Background(), config(), f, &fakeIdentity{})
	if err != nil {
		t.Fatal(err)
	}
	return c, f
}
func TestInvalidatesAllPathsAndWaitsForCompletion(t *testing.T) {
	c, f := cdn(t)
	var batch *types.InvalidationBatch
	f.create = func(in *cloudfront.CreateInvalidationInput) (*cloudfront.CreateInvalidationOutput, error) {
		if aws.ToString(in.DistributionId) != distributionID || aws.ToInt32(in.InvalidationBatch.Paths.Quantity) != 1 || len(in.InvalidationBatch.Paths.Items) != 1 || in.InvalidationBatch.Paths.Items[0] != "/*" || len(aws.ToString(in.InvalidationBatch.CallerReference)) != 32 {
			t.Fatalf("unsafe invalidation %+v", in)
		}
		batch = in.InvalidationBatch
		return &cloudfront.CreateInvalidationOutput{Invalidation: &types.Invalidation{Id: aws.String("INV1"), Status: aws.String("InProgress"), InvalidationBatch: batch}}, nil
	}
	f.get = func(in *cloudfront.GetInvalidationInput) (*cloudfront.GetInvalidationOutput, error) {
		if aws.ToString(in.DistributionId) != distributionID || aws.ToString(in.Id) != "INV1" {
			t.Fatal("wrong invalidation poll")
		}
		return &cloudfront.GetInvalidationOutput{Invalidation: &types.Invalidation{Id: aws.String("INV1"), Status: aws.String("Completed"), InvalidationBatch: batch}}, nil
	}
	if err := c.InvalidateProject(context.Background(), "my-app"); err != nil {
		t.Fatal(err)
	}
	if len(f.calls) != 4 || f.calls[3] != "poll" {
		t.Fatalf("did not wait %v", f.calls)
	}
	if url, err := c.Endpoint(context.Background(), "my-app"); err != nil || url != "https://d123.cloudfront.net" {
		t.Fatalf("endpoint %q %v", url, err)
	}
}
func TestRejectsForeignDistributionBeforeInvalidation(t *testing.T) {
	for _, mutate := range []func(*fakeCF){func(f *fakeCF) { f.tags = nil }, func(f *fakeCF) {
		f.distribution.ARN = aws.String("arn:aws:cloudfront::999999999999:distribution/E123TEST")
	}, func(f *fakeCF) {
		f.distribution.DistributionConfig.Origins.Items[0].OriginPath = aws.String("/sites/other")
	}, func(f *fakeCF) { f.distribution.DistributionConfig.Origins.Items[0].OriginAccessControlId = nil }, func(f *fakeCF) { f.distribution.Status = aws.String("InProgress") }, func(f *fakeCF) {
		f.distribution.DistributionConfig.ContinuousDeploymentPolicyId = aws.String("policy-123")
	}, func(f *fakeCF) { f.distribution.DistributionConfig.Staging = aws.Bool(true) }, func(f *fakeCF) { f.distribution.DomainName = aws.String("foreign.cloudfront.net") }} {
		c, f := cdn(t)
		mutate(f)
		if err := c.InvalidateProject(context.Background(), "my-app"); err == nil {
			t.Fatal("accepted foreign or incompatible distribution")
		}
		for _, call := range f.calls {
			if call == "create" {
				t.Fatal("invalidated rejected distribution")
			}
		}
	}
}
func TestUnknownProjectAndIdentityFailClosed(t *testing.T) {
	c, f := cdn(t)
	if err := c.InvalidateProject(context.Background(), "other-app"); err == nil || len(f.calls) != 0 {
		t.Fatal("unknown project accessed AWS")
	}
	if _, err := newWithClients(context.Background(), config(), f, &fakeIdentity{account: "999999999999"}); err == nil || len(f.calls) != 0 {
		t.Fatal("wrong identity accepted")
	}
}
func TestTimeoutAndPollIdentityMismatch(t *testing.T) {
	for _, mismatch := range []bool{false, true} {
		c, f := cdn(t)
		var batch *types.InvalidationBatch
		f.create = func(in *cloudfront.CreateInvalidationInput) (*cloudfront.CreateInvalidationOutput, error) {
			batch = in.InvalidationBatch
			return &cloudfront.CreateInvalidationOutput{Invalidation: &types.Invalidation{Id: aws.String("INV1"), Status: aws.String("InProgress"), InvalidationBatch: batch}}, nil
		}
		f.get = func(*cloudfront.GetInvalidationInput) (*cloudfront.GetInvalidationOutput, error) {
			id := "INV1"
			if mismatch {
				id = "FOREIGN"
			}
			return &cloudfront.GetInvalidationOutput{Invalidation: &types.Invalidation{Id: aws.String(id), Status: aws.String("InProgress"), InvalidationBatch: batch}}, nil
		}
		err := c.InvalidateProject(context.Background(), "my-app")
		if mismatch {
			if err == nil {
				t.Fatal("accepted foreign poll ID")
			}
		} else if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("timeout %v", err)
		}
	}
}
func TestRejectsSharedDistributionBindings(t *testing.T) {
	_, f := cdn(t)
	cfg := config()
	cfg.Bindings["other-app"] = cfg.Bindings["my-app"]
	if _, err := newWithClients(context.Background(), cfg, f, &fakeIdentity{}); err == nil {
		t.Fatal("allowed whole-distribution invalidation to affect multiple projects")
	}
}
