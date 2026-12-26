// Package ecr manages container image repositories and digests in ECR.
package ecr

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"Zero_Devops/worker_server/internal/artifacts"
	deploydomain "Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/config"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	awsecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

const maxRepositoryNameLength = 256

type api interface {
	Options() awsecr.Options
	DescribeRepositories(context.Context, *awsecr.DescribeRepositoriesInput, ...func(*awsecr.Options)) (*awsecr.DescribeRepositoriesOutput, error)
	CreateRepository(context.Context, *awsecr.CreateRepositoryInput, ...func(*awsecr.Options)) (*awsecr.CreateRepositoryOutput, error)
	GetAuthorizationToken(context.Context, *awsecr.GetAuthorizationTokenInput, ...func(*awsecr.Options)) (*awsecr.GetAuthorizationTokenOutput, error)
	DescribeImages(context.Context, *awsecr.DescribeImagesInput, ...func(*awsecr.Options)) (*awsecr.DescribeImagesOutput, error)
}

type identityAPI interface {
	GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error)
}

// Config pins ECR operations to an approved AWS account and repository prefix.
type Config struct {
	AccountID        string
	Region           string
	RepositoryPrefix string
	RegistryHost     string
	EndpointURL      string
}

// Registry provides ECR repository and image operations.
type Registry struct {
	client    api
	identity  identityAPI
	config    Config
	registry  string
	partition string
}

var (
	accountIDPattern        = regexp.MustCompile(`^\d{12}$`)
	regionNamePattern       = regexp.MustCompile(`^[a-z]{2}(?:-[a-z0-9]+)+-\d+$`)
	repositoryPrefixPattern = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)
	repositoryTagPattern    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	imageDigestPattern      = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
)

// New creates an ECR registry adapter from AWS configuration.
func New(ctx context.Context, cfg Config, sdk aws.Config) (*Registry, error) {
	client := awsecr.NewFromConfig(sdk, func(o *awsecr.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	})
	identity := sts.NewFromConfig(sdk, func(o *sts.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	})
	return NewWithClients(ctx, cfg, client, identity)
}

// NewWithClients verifies registry configuration using the supplied AWS clients.
func NewWithClients(ctx context.Context, cfg Config, client api, identity identityAPI) (*Registry, error) {
	if err := config.ValidateEmulatorEndpoint(cfg.EndpointURL); err != nil {
		return nil, fmt.Errorf("ecr: invalid emulator endpoint: %w", err)
	}
	if cfg.EndpointURL != "" && strings.TrimSpace(cfg.RegistryHost) == "" {
		return nil, errors.New("ecr: emulator endpoint requires an explicit registry host")
	}
	if client == nil || identity == nil || !accountIDPattern.MatchString(cfg.AccountID) || !regionNamePattern.MatchString(cfg.Region) ||
		!repositoryPrefixPattern.MatchString(cfg.RepositoryPrefix) || len(cfg.RepositoryPrefix) > 200 || client.Options().Region != cfg.Region {
		return nil, errors.New("ecr: invalid clients, account, region or repository prefix")
	}
	registry, err := registryHost(cfg)
	if err != nil {
		return nil, err
	}
	out, err := identity.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return nil, fmt.Errorf("ecr: verify caller identity: %w", err)
	}
	if out == nil || aws.ToString(out.Account) != cfg.AccountID {
		return nil, errors.New("ecr: caller account does not match configured account")
	}
	caller, err := arn.Parse(aws.ToString(out.Arn))
	if err != nil || caller.AccountID != cfg.AccountID || (caller.Service != "sts" && caller.Service != "iam") {
		return nil, errors.New("ecr: caller ARN or account is invalid")
	}
	return &Registry{client: client, identity: identity, config: cfg, registry: registry, partition: caller.Partition}, nil
}

func registryHost(cfg Config) (string, error) {
	registry := strings.TrimSpace(cfg.RegistryHost)
	if registry == "" {
		registry = cfg.AccountID + ".dkr.ecr." + cfg.Region + ".amazonaws.com"
	}
	if parsed, err := url.Parse("https://" + registry); err != nil || parsed.Host != registry || parsed.Path != "" || parsed.User != nil ||
		parsed.RawQuery != "" || parsed.Fragment != "" {
		return "", errors.New("ecr: invalid registry host")
	}
	return registry, nil
}

func (r *Registry) repositoryName(project string) (string, error) {
	if len(project) < 2 || len(project) > 39 || !awsProjectPattern.MatchString(project) {
		return "", fmt.Errorf("ecr: invalid project key %q", project)
	}
	name := r.config.RepositoryPrefix + "/" + project
	if len(name) > maxRepositoryNameLength {
		return "", errors.New("ecr: repository name exceeds 256 characters")
	}
	return name, nil
}

var awsProjectPattern = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,37}[a-z0-9]$`)

func (r *Registry) repositoryURI(name string) string { return r.registry + "/" + name }

func (r *Registry) verifyRepository(repo *types.Repository, name string) (string, error) {
	if repo == nil || aws.ToString(repo.RegistryId) != r.config.AccountID || aws.ToString(repo.RepositoryName) != name ||
		repo.ImageTagMutability != types.ImageTagMutabilityImmutable {
		return "", errors.New("ecr: repository identity or immutable-tag setting mismatch")
	}
	wantURI := r.repositoryURI(name)
	wantARN := fmt.Sprintf("arn:%s:ecr:%s:%s:repository/%s", r.partition, r.config.Region, r.config.AccountID, name)
	if aws.ToString(repo.RepositoryUri) != wantURI || aws.ToString(repo.RepositoryArn) != wantARN {
		return "", errors.New("ecr: repository URI or ARN does not match trusted account, region and prefix")
	}
	return wantURI, nil
}

// EnsureRepository creates or validates the project's repository.
func (r *Registry) EnsureRepository(ctx context.Context, project string) (string, error) {
	name, err := r.repositoryName(project)
	if err != nil {
		return "", err
	}
	describe := func() (*awsecr.DescribeRepositoriesOutput, error) {
		return r.client.DescribeRepositories(ctx, &awsecr.DescribeRepositoriesInput{RegistryId: aws.String(r.config.AccountID), RepositoryNames: []string{name}})
	}
	out, err := describe()
	if err != nil {
		var missing *types.RepositoryNotFoundException
		if !errors.As(err, &missing) {
			return "", fmt.Errorf("ecr: describe repository: %w", err)
		}
	}
	if err != nil || out == nil || len(out.Repositories) == 0 {
		created, createErr := r.client.CreateRepository(ctx, &awsecr.CreateRepositoryInput{
			RegistryId: aws.String(r.config.AccountID), RepositoryName: aws.String(name), ImageTagMutability: types.ImageTagMutabilityImmutable,
		})
		if createErr == nil {
			if created == nil {
				return "", errors.New("ecr: empty create repository response")
			}
			return r.verifyRepository(created.Repository, name)
		}
		var exists *types.RepositoryAlreadyExistsException
		if !errors.As(createErr, &exists) {
			return "", fmt.Errorf("ecr: create repository: %w", createErr)
		}
		out, err = describe()
		if err != nil {
			return "", fmt.Errorf("ecr: describe repository after create race: %w", err)
		}
	}
	if out == nil || len(out.Repositories) != 1 || out.NextToken != nil {
		return "", errors.New("ecr: unexpected repository response")
	}
	return r.verifyRepository(&out.Repositories[0], name)
}

// Authorization obtains credentials for publishing an image.
func (r *Registry) Authorization(ctx context.Context, registryHost string) (string, string, error) {
	if registryHost != r.registry {
		return "", "", errors.New("ecr: authorization requested for a foreign registry")
	}
	out, err := r.client.GetAuthorizationToken(ctx, &awsecr.GetAuthorizationTokenInput{RegistryIds: []string{r.config.AccountID}})
	if err != nil {
		return "", "", fmt.Errorf("ecr: get authorization token: %w", err)
	}
	if out == nil || len(out.AuthorizationData) != 1 {
		return "", "", errors.New("ecr: unexpected authorization response")
	}
	data := out.AuthorizationData[0]
	endpoint, err := url.Parse(aws.ToString(data.ProxyEndpoint))
	if err != nil || endpoint.Host != registryHost || (endpoint.Scheme != "https" && endpoint.Scheme != "http") || endpoint.User != nil || endpoint.Path != "" {
		return "", "", errors.New("ecr: authorization endpoint does not match trusted registry")
	}
	decoded, err := base64.StdEncoding.DecodeString(aws.ToString(data.AuthorizationToken))
	if err != nil {
		return "", "", fmt.Errorf("ecr: decode authorization token: %w", err)
	}
	username, password, ok := strings.Cut(string(decoded), ":")
	if !ok || username != "AWS" || password == "" {
		return "", "", errors.New("ecr: malformed authorization token")
	}
	return username, password, nil
}

// ImageDigest resolves an image reference to its digest.
func (r *Registry) ImageDigest(ctx context.Context, repositoryURI, tag string) (string, error) {
	if !repositoryTagPattern.MatchString(tag) {
		return "", errors.New("ecr: invalid image tag")
	}
	project := repositoryURI[strings.LastIndex(repositoryURI, "/")+1:]
	name, err := r.repositoryName(project)
	if err != nil || repositoryURI != r.repositoryURI(name) {
		return "", errors.New("ecr: repository URI is outside the trusted project namespace")
	}
	out, err := r.client.DescribeImages(ctx, &awsecr.DescribeImagesInput{
		RegistryId: aws.String(r.config.AccountID), RepositoryName: aws.String(name), ImageIds: []types.ImageIdentifier{{ImageTag: aws.String(tag)}},
	})
	if err != nil {
		var missing *types.ImageNotFoundException
		if errors.As(err, &missing) {
			return "", errors.New("ecr: pushed image tag was not found")
		}
		return "", fmt.Errorf("ecr: describe image: %w", err)
	}
	if out == nil || len(out.ImageDetails) != 1 || out.NextToken != nil {
		return "", errors.New("ecr: unexpected image response")
	}
	image := out.ImageDetails[0]
	if aws.ToString(image.RegistryId) != r.config.AccountID || aws.ToString(image.RepositoryName) != name ||
		image.ImageStatus != types.ImageStatusActive || !imageDigestPattern.MatchString(aws.ToString(image.ImageDigest)) || !containsString(image.ImageTags, tag) {
		return "", errors.New("ecr: image identity, tag, status or digest mismatch")
	}
	return aws.ToString(image.ImageDigest), nil
}

// EnsureRepo adapts the build-stage registry to the deployment-stage port.
func (r *Registry) EnsureRepo(ctx context.Context, project string) (string, error) {
	return r.EnsureRepository(ctx, project)
}

// ImageExists checks whether the registry contains the specified image.
func (r *Registry) ImageExists(ctx context.Context, repositoryURI, digest string) (bool, error) {
	if !imageDigestPattern.MatchString(digest) {
		return false, errors.New("ecr: invalid immutable image digest")
	}
	prefix := r.registry + "/" + r.config.RepositoryPrefix + "/"
	if !strings.HasPrefix(repositoryURI, prefix) {
		return false, errors.New("ecr: repository URI is outside the trusted namespace")
	}
	project := strings.TrimPrefix(repositoryURI, prefix)
	name, err := r.repositoryName(project)
	if err != nil || repositoryURI != r.repositoryURI(name) {
		return false, errors.New("ecr: invalid project repository URI")
	}
	out, err := r.client.DescribeImages(ctx, &awsecr.DescribeImagesInput{
		RegistryId: aws.String(r.config.AccountID), RepositoryName: aws.String(name),
		ImageIds: []types.ImageIdentifier{{ImageDigest: aws.String(digest)}},
	})
	if err != nil {
		var missing *types.ImageNotFoundException
		if errors.As(err, &missing) {
			return false, nil
		}
		return false, fmt.Errorf("ecr: describe deployed image: %w", err)
	}
	if out == nil || len(out.ImageDetails) != 1 || out.NextToken != nil {
		return false, errors.New("ecr: unexpected deployed image response")
	}
	image := out.ImageDetails[0]
	if aws.ToString(image.RegistryId) != r.config.AccountID || aws.ToString(image.RepositoryName) != name ||
		aws.ToString(image.ImageDigest) != digest || image.ImageStatus != types.ImageStatusActive {
		return false, errors.New("ecr: deployed image does not match trusted repository and digest")
	}
	return true, nil
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

var _ artifacts.ECRRegistry = (*Registry)(nil)
var _ deploydomain.ImageRegistry = (*Registry)(nil)
