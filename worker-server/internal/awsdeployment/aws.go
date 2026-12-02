package awsdeployment

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"time"

	"Zero_Devops/worker_server/internal/awsdeployment/artifact"
	"Zero_Devops/worker_server/internal/awsdeployment/awsservice/alb"
	"Zero_Devops/worker_server/internal/awsdeployment/awsservice/cf"
	"Zero_Devops/worker_server/internal/awsdeployment/awsservice/ecs"
	awsstatic "Zero_Devops/worker_server/internal/awsdeployment/awsservice/s3"
	"Zero_Devops/worker_server/internal/awsdeployment/deployservice"
	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/httpcheck"
	"Zero_Devops/worker_server/internal/awsdeployment/routing"
	"Zero_Devops/worker_server/internal/awsdeployment/store/dynamodb"
	"Zero_Devops/worker_server/internal/awsservice/ecr"

	"github.com/aws/aws-sdk-go-v2/aws"
)

// AWSConfig contains only non-secret identifiers for the shared deployment platform.
type AWSConfig struct {
	AccountID, Region, EndpointURL, Namespace  string
	DynamoDBTable                              string
	ArtifactBucket, ArtifactPrefix             string
	SiteBucket, SitePrefix                     string
	ECRRepositoryPrefix                        string
	CloudFrontBindings                         map[string]cf.Binding
	ListenerARN, VPCID, ALBPrefix, BaseDomain  string
	ALBPort                                    int32
	ALBMinPriority, ALBMaxPriority             int
	ALBPriorityAttempts                        int
	ECSClusterARN, ECSExecutionRoleARN         string
	ECSTaskRoleARN, ECSLogGroup, ECSContainer  string
	ECSPort, ECSDesiredCount                   int32
	ECSSubnets, ECSSecurityGroups              []string
	ECSAssignPublicIP                          bool
	ECSEndpointScheme                          string
	ECSPollInterval, ECSStabilityTimeout       time.Duration
	CloudFrontPollInterval, CloudFrontTimeout  time.Duration
	StaticRollbackTimeout, ListenerLockTimeout time.Duration
	ArtifactLimits                             artifact.Limits
}

// NewAWSCoordinator wires the already-tested AWS adapters and deployer core.
// It validates identities and platform resource metadata before returning.
func NewAWSCoordinator(ctx context.Context, cfg AWSConfig, sdk aws.Config, registry *ecr.Registry) (*Coordinator, error) {
	if registry == nil || cfg.EndpointURL != "" && !validAWSEndpoint(cfg.EndpointURL) {
		return nil, errors.New("AWS deployment requires a trusted ECR registry and valid endpoint")
	}
	state, err := dynamodb.New(ctx, dynamodb.Config{
		AccountID: cfg.AccountID, Region: cfg.Region, Table: cfg.DynamoDBTable,
		Namespace: cfg.Namespace, EndpointURL: cfg.EndpointURL,
	}, sdk)
	if err != nil {
		return nil, err
	}
	lockTimeout := cfg.ListenerLockTimeout
	if lockTimeout <= 0 {
		lockTimeout = 10 * time.Second
	}
	listenerLocks := &dynamodb.ListenerLocks{Store: state, ReleaseTimeout: lockTimeout}
	siteStore, err := awsstatic.New(ctx, awsstatic.Config{
		AccountID: cfg.AccountID, Region: cfg.Region, EndpointURL: cfg.EndpointURL,
		ArtifactBucket: cfg.ArtifactBucket, ArtifactPrefix: cfg.ArtifactPrefix,
		SiteBucket: cfg.SiteBucket, SitePrefix: cfg.SitePrefix, Limits: cfg.ArtifactLimits,
	}, sdk)
	if err != nil {
		return nil, err
	}
	cdn, err := cf.New(ctx, cf.Config{
		AccountID: cfg.AccountID, Namespace: cfg.Namespace, Bindings: cfg.CloudFrontBindings,
		PollInterval: cfg.CloudFrontPollInterval, Timeout: cfg.CloudFrontTimeout, EndpointURL: cfg.EndpointURL,
	}, sdk)
	if err != nil {
		return nil, err
	}
	router, err := alb.New(ctx, alb.Config{
		AccountID: cfg.AccountID, Region: cfg.Region, ListenerARN: cfg.ListenerARN, VPCID: cfg.VPCID,
		Namespace: cfg.Namespace, Prefix: cfg.ALBPrefix, BaseDomain: cfg.BaseDomain,
		Port: cfg.ALBPort, MinPriority: cfg.ALBMinPriority, MaxPriority: cfg.ALBMaxPriority,
		MaxAttempts: cfg.ALBPriorityAttempts, EndpointURL: cfg.EndpointURL,
	}, sdk, listenerLocks)
	if err != nil {
		return nil, err
	}
	runner, err := ecs.New(ctx, ecs.Config{
		AccountID: cfg.AccountID, Region: cfg.Region, ClusterARN: cfg.ECSClusterARN,
		Namespace: cfg.Namespace, RepositoryPrefix: cfg.ECRRepositoryPrefix, BaseDomain: cfg.BaseDomain,
		ExecutionRoleARN: cfg.ECSExecutionRoleARN, TaskRoleARN: cfg.ECSTaskRoleARN, LogGroup: cfg.ECSLogGroup,
		ContainerName: cfg.ECSContainer, ContainerPort: cfg.ECSPort, Subnets: cfg.ECSSubnets,
		SecurityGroups: cfg.ECSSecurityGroups, AssignPublicIP: cfg.ECSAssignPublicIP,
		DesiredCount: cfg.ECSDesiredCount, EndpointScheme: cfg.ECSEndpointScheme,
		PollInterval: cfg.ECSPollInterval, StabilityTimeout: cfg.ECSStabilityTimeout,
		EndpointURL: cfg.EndpointURL,
	}, sdk, router)
	if err != nil {
		return nil, err
	}
	staticChecker, err := httpcheck.NewStatic(&http.Client{}, 10*time.Second)
	if err != nil {
		return nil, err
	}
	dynamicChecker, err := httpcheck.New(&http.Client{}, 10*time.Second)
	if err != nil {
		return nil, err
	}
	return &Coordinator{
		State: state,
		Static: &StaticDeployer{Dependencies: deployservice.StaticDependencies{
			Artifacts: siteStore, Site: siteStore, CDN: cdn, Endpoint: cdn,
			VersionChecker: staticChecker, Releases: state, RollbackTimeout: cfg.StaticRollbackTimeout,
		}},
		Dynamic: &DynamicDeployer{Dependencies: deployservice.DynamicDependencies{
			Registry: registry, Runner: runner, VersionChecker: dynamicChecker,
		}},
	}, nil
}

func validAWSEndpoint(endpoint string) bool {
	parsed, err := url.Parse(endpoint)
	return err == nil && (parsed.Scheme == "http" || parsed.Scheme == "https") && parsed.Host != "" && parsed.User == nil && (parsed.Path == "" || parsed.Path == "/") && parsed.RawQuery == "" && parsed.Fragment == ""
}

var _ routing.HostLock = (*dynamodb.ListenerLocks)(nil)
var _ domain.ReleaseStore = (*dynamodb.Store)(nil)
