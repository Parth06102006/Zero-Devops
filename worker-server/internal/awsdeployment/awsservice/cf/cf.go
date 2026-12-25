// Package cf implements project-bound CloudFront invalidation and endpoints.
// Distributions must be separately provisioned; this adapter never creates one.
package cf

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	cloudfront "github.com/aws/aws-sdk-go-v2/service/cloudfront"
	"github.com/aws/aws-sdk-go-v2/service/cloudfront/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/routing"
)

const invalidateAllPaths = "/*"

type api interface {
	GetDistribution(context.Context, *cloudfront.GetDistributionInput, ...func(*cloudfront.Options)) (*cloudfront.GetDistributionOutput, error)
	ListTagsForResource(context.Context, *cloudfront.ListTagsForResourceInput, ...func(*cloudfront.Options)) (*cloudfront.ListTagsForResourceOutput, error)
	CreateInvalidation(context.Context, *cloudfront.CreateInvalidationInput, ...func(*cloudfront.Options)) (*cloudfront.CreateInvalidationOutput, error)
	GetInvalidation(context.Context, *cloudfront.GetInvalidationInput, ...func(*cloudfront.Options)) (*cloudfront.GetInvalidationOutput, error)
}
type identityAPI interface {
	GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error)
}

// Binding explicitly maps one project to its own distribution and S3 origin.
// No shared wildcard host mapping is assumed or invented by this adapter.
type Binding struct {
	DistributionID string
	Hostname       string
	OriginDomain   string
	OriginPath     string
}

// Config defines the settings required by this adapter.
type Config struct {
	AccountID, Namespace, EndpointURL string
	Bindings                          map[string]Binding
	PollInterval, Timeout             time.Duration
}

// CDN manages project bindings and invalidation in CloudFront.
type CDN struct {
	client api
	cfg    Config
}

// New verifies account identity. Each project operation rechecks distribution
// ownership and the exact origin before any invalidation. Construction uses STS.
func New(ctx context.Context, cfg Config, sdk aws.Config) (*CDN, error) {
	endpoint := func(o *cloudfront.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	}
	stsEndpoint := func(o *sts.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	}
	return newWithClients(ctx, cfg, cloudfront.NewFromConfig(sdk, endpoint), sts.NewFromConfig(sdk, stsEndpoint))
}
func newWithClients(ctx context.Context, cfg Config, client api, identity identityAPI) (*CDN, error) {
	if client == nil || identity == nil || len(cfg.AccountID) != 12 || strings.Trim(cfg.AccountID, "0123456789") != "" || cfg.Namespace == "" ||
		cfg.PollInterval <= 0 || cfg.Timeout <= 0 || len(cfg.Bindings) == 0 {
		return nil, errors.New("cf: clients, account, namespace, bindings and positive timeouts required")
	}
	bindings, err := validatedBindings(cfg.Bindings)
	if err != nil {
		return nil, err
	}
	out, err := identity.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, fmt.Errorf("cf: verify caller identity: %w", err)
	}
	if out == nil || aws.ToString(out.Account) != cfg.AccountID {
		return nil, errors.New("cf: caller account mismatch")
	}
	id, err := arn.Parse(aws.ToString(out.Arn))
	if err != nil || id.Partition != "aws" || id.AccountID != cfg.AccountID || (id.Service != "sts" && id.Service != "iam") {
		return nil, errors.New("cf: caller ARN mismatch")
	}
	cfg.Bindings = bindings
	return &CDN{client: client, cfg: cfg}, nil
}
func validatedBindings(input map[string]Binding) (map[string]Binding, error) {
	bindings := map[string]Binding{}
	ids := map[string]bool{}
	hosts := map[string]bool{}
	for project, b := range input {
		if err := routing.ValidateProject(project); err != nil {
			return nil, err
		}
		if err := routing.ValidateHostname(b.Hostname); err != nil {
			return nil, err
		}
		if err := routing.ValidateHostname(b.OriginDomain); err != nil {
			return nil, err
		}
		if b.DistributionID == "" || strings.Trim(b.DistributionID, "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789") != "" || ids[b.DistributionID] ||
			hosts[b.Hostname] || !strings.HasSuffix(b.OriginDomain, ".amazonaws.com") || !strings.HasPrefix(b.OriginPath, "/") ||
			path.Clean(b.OriginPath) != b.OriginPath || !strings.HasSuffix(b.OriginPath, "/"+project) || strings.HasSuffix(b.OriginPath, "/") ||
			strings.Contains(b.OriginPath, "..") || strings.ContainsAny(b.OriginPath, "\\?#%") {
			return nil, errors.New("cf: invalid or shared project distribution binding")
		}
		ids[b.DistributionID] = true
		hosts[b.Hostname] = true
		bindings[project] = b
	}
	return bindings, nil
}

func (c *CDN) binding(ctx context.Context, project string) (Binding, error) {
	if err := routing.ValidateProject(project); err != nil {
		return Binding{}, err
	}
	b, ok := c.cfg.Bindings[project]
	if !ok {
		return Binding{}, errors.New("cf: project has no approved distribution binding")
	}
	out, err := c.client.GetDistribution(ctx, &cloudfront.GetDistributionInput{Id: aws.String(b.DistributionID)})
	if err != nil {
		return Binding{}, fmt.Errorf("cf: describe project distribution: %w", err)
	}
	if out == nil || out.Distribution == nil {
		return Binding{}, errors.New("cf: empty distribution response")
	}
	d := out.Distribution
	resource := "arn:aws:cloudfront::" + c.cfg.AccountID + ":distribution/" + b.DistributionID
	if aws.ToString(d.ARN) != resource || aws.ToString(d.Id) != b.DistributionID || aws.ToString(d.Status) != "Deployed" || d.DistributionConfig == nil {
		return Binding{}, errors.New("cf: distribution identity or deployment status mismatch")
	}
	if err := c.verifyOwnership(ctx, project, resource); err != nil {
		return Binding{}, err
	}
	if err := verifyOrigin(d.DistributionConfig, b); err != nil {
		return Binding{}, err
	}
	if err := verifyCacheBehavior(d.DistributionConfig.DefaultCacheBehavior); err != nil {
		return Binding{}, err
	}
	cfg := d.DistributionConfig
	if b.Hostname != aws.ToString(d.DomainName) && (cfg.Aliases == nil || !slices.Contains(cfg.Aliases.Items, b.Hostname)) {
		return Binding{}, errors.New("cf: endpoint hostname is not bound to distribution")
	}
	return b, nil
}

func (c *CDN) verifyOwnership(ctx context.Context, project, resource string) error {
	tags, err := c.client.ListTagsForResource(ctx, &cloudfront.ListTagsForResourceInput{Resource: aws.String(resource)})
	if err != nil {
		return fmt.Errorf("cf: read distribution tags: %w", err)
	}
	if tags == nil || tags.Tags == nil {
		return errors.New("cf: missing distribution ownership")
	}
	values := map[string]string{}
	for _, tag := range tags.Tags.Items {
		key := aws.ToString(tag.Key)
		if _, duplicate := values[key]; duplicate {
			return errors.New("cf: duplicate ownership tag")
		}
		values[key] = aws.ToString(tag.Value)
	}
	if values["deployer:project"] != project || values["deployer:namespace"] != c.cfg.Namespace {
		return errors.New("cf: distribution ownership mismatch")
	}
	return nil
}

func verifyOrigin(cfg *types.DistributionConfig, b Binding) error {
	if aws.ToString(cfg.ContinuousDeploymentPolicyId) != "" || aws.ToBool(cfg.Staging) {
		return errors.New("cf: staging/continuous-deployment routing is not supported")
	}
	if !aws.ToBool(cfg.Enabled) || cfg.Origins == nil || aws.ToInt32(cfg.Origins.Quantity) != 1 || len(cfg.Origins.Items) != 1 ||
		cfg.DefaultCacheBehavior == nil || (cfg.CacheBehaviors != nil && (aws.ToInt32(cfg.CacheBehaviors.Quantity) != 0 || len(cfg.CacheBehaviors.Items) != 0)) {
		return errors.New("cf: project distribution must have a single S3 origin and default behavior")
	}
	origin := cfg.Origins.Items[0]
	if aws.ToString(origin.DomainName) != b.OriginDomain || aws.ToString(origin.OriginPath) != b.OriginPath || origin.S3OriginConfig == nil ||
		aws.ToString(origin.OriginAccessControlId) == "" || aws.ToString(cfg.DefaultCacheBehavior.TargetOriginId) != aws.ToString(origin.Id) ||
		aws.ToString(cfg.DefaultRootObject) != "index.html" {
		return errors.New("cf: project origin configuration mismatch")
	}
	return nil
}

func verifyCacheBehavior(behavior *types.DefaultCacheBehavior) error {
	if behavior.ViewerProtocolPolicy != types.ViewerProtocolPolicyRedirectToHttps && behavior.ViewerProtocolPolicy != types.ViewerProtocolPolicyHttpsOnly {
		return errors.New("cf: HTTPS viewer policy required")
	}
	if (behavior.FunctionAssociations != nil && (aws.ToInt32(behavior.FunctionAssociations.Quantity) != 0 ||
		len(behavior.FunctionAssociations.Items) != 0)) || (behavior.LambdaFunctionAssociations != nil &&
		(aws.ToInt32(behavior.LambdaFunctionAssociations.Quantity) != 0 || len(behavior.LambdaFunctionAssociations.Items) != 0)) {
		return errors.New("cf: request-rewriting functions are not supported by project binding")
	}
	return nil
}

// Endpoint returns the public URL for the bound project.
func (c *CDN) Endpoint(ctx context.Context, project string) (string, error) {
	b, err := c.binding(ctx, project)
	if err != nil {
		return "", err
	}
	return "https://" + b.Hostname, nil
}
func validInvalidation(i *types.Invalidation, id, caller string) error {
	if i == nil || aws.ToString(i.Id) == "" || (id != "" && aws.ToString(i.Id) != id) ||
		i.InvalidationBatch == nil || aws.ToString(i.InvalidationBatch.CallerReference) != caller || i.InvalidationBatch.Paths == nil ||
		aws.ToInt32(i.InvalidationBatch.Paths.Quantity) != 1 || !slices.Equal(i.InvalidationBatch.Paths.Items, []string{invalidateAllPaths}) {
		return errors.New("cf: invalidation identity or scope mismatch")
	}
	if aws.ToString(i.Status) != "Completed" && aws.ToString(i.Status) != "InProgress" {
		return errors.New("cf: unknown invalidation status")
	}
	return nil
}

// InvalidateProject invalidates the whole dedicated distribution, including /
// and mutable assets, then waits for completion under a bounded timeout.
func (c *CDN) InvalidateProject(ctx context.Context, project string) error {
	ctx, cancel := context.WithTimeout(ctx, c.cfg.Timeout)
	defer cancel()
	b, err := c.binding(ctx, project)
	if err != nil {
		return err
	}
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return err
	}
	caller := hex.EncodeToString(random[:])
	out, err := c.client.CreateInvalidation(ctx, &cloudfront.CreateInvalidationInput{DistributionId: aws.String(b.DistributionID),
		InvalidationBatch: &types.InvalidationBatch{CallerReference: aws.String(caller),
			Paths: &types.Paths{Quantity: aws.Int32(1), Items: []string{invalidateAllPaths}}}})
	if err != nil {
		return fmt.Errorf("cf: create invalidation (may have applied): %w", err)
	}
	if out == nil {
		return errors.New("cf: empty invalidation response")
	}
	if err := validInvalidation(out.Invalidation, "", caller); err != nil {
		return err
	}
	invalidation := out.Invalidation
	id := aws.ToString(invalidation.Id)
	for aws.ToString(invalidation.Status) != "Completed" {
		timer := time.NewTimer(c.cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("cf: wait invalidation: %w", ctx.Err())
		case <-timer.C:
		}
		out, err := c.client.GetInvalidation(ctx, &cloudfront.GetInvalidationInput{DistributionId: aws.String(b.DistributionID), Id: aws.String(id)})
		if err != nil {
			return fmt.Errorf("cf: read invalidation: %w", err)
		}
		if out == nil {
			return errors.New("cf: empty poll response")
		}
		if err := validInvalidation(out.Invalidation, id, caller); err != nil {
			return err
		}
		invalidation = out.Invalidation
	}
	return nil
}

var _ domain.StaticCDN = (*CDN)(nil)
var _ domain.StaticEndpoint = (*CDN)(nil)
