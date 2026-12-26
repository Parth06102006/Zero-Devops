// Package ecs implements digest-pinned Fargate deployments behind an injected
// ALB routing adapter. It is not wired into the executable yet.
package ecs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	awsecs "github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"Zero_Devops/worker_server/internal/awsdeployment/digest"
	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/routing"
)

const (
	minimumHealthyPercent   = 100
	maximumRolloutPercent   = 200
	healthCheckGraceSeconds = 30
)

const awsPartition = "aws"

const ownerKey = "deployer:project"
const namespaceKey = "deployer:namespace"

// MaxStabilityTimeout keeps cancellation-independent rollback within the
// executable's 16-minute drain, with time for persistence and lock cleanup.
const MaxStabilityTimeout = 15 * time.Minute

// Routes must verify target-group name, project ownership, account, region,
// VPC and configuration. Ensure also creates/reconciles the host rule under a
// distributed listener-wide lock. TargetGroup is read-only and fails if absent.
// A process-local lock is not an acceptable production implementation.
type Routes interface {
	Ensure(context.Context, string) (targetGroupARN string, err error)
	TargetGroup(context.Context, string) (targetGroupARN string, err error)
}

type api interface {
	Options() awsecs.Options
	DescribeServices(context.Context, *awsecs.DescribeServicesInput, ...func(*awsecs.Options)) (*awsecs.DescribeServicesOutput, error)
	RegisterTaskDefinition(context.Context, *awsecs.RegisterTaskDefinitionInput, ...func(*awsecs.Options)) (*awsecs.RegisterTaskDefinitionOutput, error)
	DescribeTaskDefinition(context.Context, *awsecs.DescribeTaskDefinitionInput, ...func(*awsecs.Options)) (*awsecs.DescribeTaskDefinitionOutput, error)
	CreateService(context.Context, *awsecs.CreateServiceInput, ...func(*awsecs.Options)) (*awsecs.CreateServiceOutput, error)
	UpdateService(context.Context, *awsecs.UpdateServiceInput, ...func(*awsecs.Options)) (*awsecs.UpdateServiceOutput, error)
}

type identityAPI interface {
	GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error)
}

// Config is the trusted shared platform, not request input. This initial
// adapter supports commercial AWS, Linux x86_64, and a 256 CPU/512 MiB task.
// Changing task sizing or network policy requires explicit configuration work.
type Config struct {
	AccountID, Region, ClusterARN           string
	Namespace, RepositoryPrefix, BaseDomain string
	EndpointURL                             string
	ExecutionRoleARN, TaskRoleARN, LogGroup string
	ContainerName                           string
	ContainerPort                           int32
	Subnets, SecurityGroups                 []string
	AssignPublicIP                          bool
	DesiredCount                            int32
	EndpointScheme                          string
	PollInterval, StabilityTimeout          time.Duration
}

// Runner requires an external distributed project lock covering the entire
// deployment, including rollback. The mutex below only protects bookkeeping;
// it does not claim to coordinate deployments across processes.
type Runner struct {
	client      api
	routes      Routes
	cfg         Config
	clusterName string
	mu          sync.Mutex
	expected    map[string]string
}

var ecsName = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[_-][a-z0-9]+)*$`)
var containerName = regexp.MustCompile(`^[a-zA-Z0-9_-]+$`)
var component = regexp.MustCompile(`^[a-z][a-z0-9]*(?:[._-][a-z0-9]+)*$`)
var resourceID = regexp.MustCompile(`^(subnet|sg)-(?:[a-f0-9]{8}|[a-f0-9]{17})$`)

// New creates ECS and STS clients from the same SDK configuration, then checks
// STS identity before allowing mutations. Construction performs an STS call.
func New(ctx context.Context, cfg Config, sdk aws.Config, routes Routes) (*Runner, error) {
	endpoint := func(o *awsecs.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	}
	stsEndpoint := func(o *sts.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	}
	return newWithClients(ctx, cfg, awsecs.NewFromConfig(sdk, endpoint), sts.NewFromConfig(sdk, stsEndpoint), routes)
}

func newWithClients(ctx context.Context, cfg Config, client api, identity identityAPI, routes Routes) (*Runner, error) {
	if client == nil || identity == nil || routes == nil {
		return nil, errors.New("ecs: clients and verified routing adapter are required")
	}
	clusterName, err := trustedClusterName(cfg)
	if err != nil {
		return nil, err
	}
	if len(cfg.AccountID) != 12 || strings.Trim(cfg.AccountID, "0123456789") != "" || cfg.Region == "" || strings.HasPrefix(cfg.Region, "cn-") ||
		strings.HasPrefix(cfg.Region, "us-gov-") || client.Options().Region != cfg.Region {
		return nil, errors.New("ecs: invalid account or client region")
	}
	if err := validateTaskConfig(cfg); err != nil {
		return nil, err
	}
	if err := validateRoles(cfg); err != nil {
		return nil, err
	}
	if err := validateNetwork(cfg); err != nil {
		return nil, err
	}
	if err := verifyCaller(ctx, identity, cfg.AccountID); err != nil {
		return nil, err
	}
	cfg.Subnets = slices.Clone(cfg.Subnets)
	cfg.SecurityGroups = slices.Clone(cfg.SecurityGroups)
	return &Runner{client: client, routes: routes, cfg: cfg, clusterName: clusterName, expected: map[string]string{}}, nil
}

func trustedClusterName(cfg Config) (string, error) {
	cluster, err := arn.Parse(cfg.ClusterARN)
	if err != nil || cluster.Partition != awsPartition || cluster.Service != "ecs" || cluster.AccountID != cfg.AccountID ||
		cluster.Region != cfg.Region || !strings.HasPrefix(cluster.Resource, "cluster/") ||
		!ecsName.MatchString(strings.TrimPrefix(cluster.Resource, "cluster/")) {
		return "", errors.New("ecs: invalid trusted cluster ARN")
	}
	return strings.TrimPrefix(cluster.Resource, "cluster/"), nil
}

func verifyCaller(ctx context.Context, identity identityAPI, accountID string) error {
	out, err := identity.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return fmt.Errorf("ecs: verify caller identity: %w", err)
	}
	if out == nil || aws.ToString(out.Account) != accountID {
		return errors.New("ecs: caller account mismatch")
	}
	id, err := arn.Parse(aws.ToString(out.Arn))
	if err != nil || id.Partition != awsPartition || id.AccountID != accountID || (id.Service != "sts" && id.Service != "iam") {
		return errors.New("ecs: caller ARN mismatch")
	}
	return nil
}

func validateTaskConfig(cfg Config) error {
	if !routing.ValidNamespace(cfg.Namespace) || !ecsName.MatchString(cfg.Namespace) || !component.MatchString(cfg.RepositoryPrefix) ||
		len(cfg.RepositoryPrefix) > 200 || !containerName.MatchString(cfg.ContainerName) || len(cfg.ContainerName) > 255 {
		return errors.New("ecs: invalid resource namespace, repository prefix or container name")
	}
	if err := routing.ValidateHostNamespace(cfg.BaseDomain); err != nil {
		return err
	}
	if cfg.ContainerPort < 1 || cfg.ContainerPort > 65535 || cfg.DesiredCount < 1 || cfg.DesiredCount > 10 || cfg.LogGroup == "" ||
		cfg.PollInterval <= 0 || cfg.StabilityTimeout <= 0 || cfg.StabilityTimeout > MaxStabilityTimeout || (cfg.EndpointScheme != "http" &&
		cfg.EndpointScheme != "https") {
		return errors.New("ecs: invalid port, count, logs, polling or endpoint scheme")
	}
	return nil
}

func validateRoles(cfg Config) error {
	for _, role := range []string{cfg.ExecutionRoleARN, cfg.TaskRoleARN} {
		id, err := arn.Parse(role)
		if err != nil || id.Partition != awsPartition || id.Service != "iam" || id.AccountID != cfg.AccountID || id.Region != "" ||
			!strings.HasPrefix(id.Resource, "role/") || len(id.Resource) <= len("role/") {
			return errors.New("ecs: role ARN is outside trusted account")
		}
	}
	return nil
}

func validateNetwork(cfg Config) error {
	if len(cfg.Subnets) < 1 || len(cfg.Subnets) > 16 || len(cfg.SecurityGroups) < 1 || len(cfg.SecurityGroups) > 5 {
		return errors.New("ecs: subnet and security group IDs are required")
	}
	for _, list := range []struct {
		ids    []string
		prefix string
	}{{cfg.Subnets, "subnet-"}, {cfg.SecurityGroups, "sg-"}} {
		seen := map[string]bool{}
		for _, id := range list.ids {
			if !resourceID.MatchString(id) || !strings.HasPrefix(id, list.prefix) || seen[id] {
				return errors.New("ecs: invalid or duplicate network resource ID")
			}
			seen[id] = true
		}
	}
	return nil
}

func (r *Runner) name(project string) (string, error) {
	if err := routing.ValidateProject(project); err != nil {
		return "", err
	}
	return r.cfg.Namespace + "-" + project, nil
}
func (r *Runner) tags(project string) []types.Tag {
	return []types.Tag{{Key: aws.String(ownerKey), Value: aws.String(project)}, {Key: aws.String(namespaceKey), Value: aws.String(r.cfg.Namespace)}}
}
func (r *Runner) verifyTags(tags []types.Tag, project string) error {
	found := map[string]string{}
	for _, tag := range tags {
		key := aws.ToString(tag.Key)
		if key != ownerKey && key != namespaceKey {
			continue
		}
		if _, duplicate := found[key]; duplicate {
			return errors.New("ecs: duplicate ownership tag")
		}
		found[key] = aws.ToString(tag.Value)
	}
	if found[ownerKey] != project || found[namespaceKey] != r.cfg.Namespace {
		return errors.New("ecs: resource ownership mismatch")
	}
	return nil
}
func (r *Runner) target(ctx context.Context, project string, ensure bool) (string, error) {
	var target string
	var err error
	if ensure {
		target, err = r.routes.Ensure(ctx, project)
	} else {
		target, err = r.routes.TargetGroup(ctx, project)
	}
	if err != nil {
		return "", fmt.Errorf("ecs: verify routing: %w", err)
	}
	id, err := arn.Parse(target)
	if err != nil || id.Partition != awsPartition || id.Service != "elasticloadbalancing" || id.Region != r.cfg.Region || id.AccountID != r.cfg.AccountID ||
		!strings.HasPrefix(id.Resource, "targetgroup/") || len(strings.Split(id.Resource, "/")) != 3 {
		return "", errors.New("ecs: target group ARN is outside trusted account and region")
	}
	return target, nil
}
func sameSet(a, b []string) bool {
	a = slices.Clone(a)
	b = slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}
func (r *Runner) network() *types.NetworkConfiguration {
	public := types.AssignPublicIpDisabled
	if r.cfg.AssignPublicIP {
		public = types.AssignPublicIpEnabled
	}
	return &types.NetworkConfiguration{AwsvpcConfiguration: &types.AwsVpcConfiguration{Subnets: slices.Clone(r.cfg.Subnets),
		SecurityGroups: slices.Clone(r.cfg.SecurityGroups), AssignPublicIp: public}}
}
func (r *Runner) verifyRevision(project, revision string) error {
	name, err := r.name(project)
	if err != nil {
		return err
	}
	id, err := arn.Parse(revision)
	if err != nil || id.Partition != awsPartition || id.Service != "ecs" || id.Region != r.cfg.Region || id.AccountID != r.cfg.AccountID ||
		!strings.HasPrefix(id.Resource, "task-definition/"+name+":") {
		return errors.New("ecs: revision is outside the project task family")
	}
	v := strings.TrimPrefix(id.Resource, "task-definition/"+name+":")
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || strconv.Itoa(n) != v {
		return errors.New("ecs: exact numeric task revision required")
	}
	return nil
}
func (r *Runner) describe(ctx context.Context, project, target string) (*types.Service, error) {
	name, err := r.name(project)
	if err != nil {
		return nil, err
	}
	out, err := r.client.DescribeServices(ctx, &awsecs.DescribeServicesInput{Cluster: aws.String(r.cfg.ClusterARN), Services: []string{name},
		Include: []types.ServiceField{types.ServiceFieldTags}})
	if err != nil {
		return nil, fmt.Errorf("ecs: describe service: %w", err)
	}
	if out == nil {
		return nil, errors.New("ecs: empty service response")
	}
	if len(out.Services) == 0 && len(out.Failures) == 1 && aws.ToString(out.Failures[0].Reason) == "MISSING" &&
		(aws.ToString(out.Failures[0].Arn) == name || aws.ToString(out.Failures[0].Arn) == r.serviceARN(name)) {
		return nil, nil
	}
	if len(out.Failures) != 0 || len(out.Services) != 1 {
		return nil, errors.New("ecs: unexpected service failures or response count")
	}
	s := &out.Services[0]
	if err := r.verifyService(s, project, target); err != nil {
		return nil, err
	}
	return s, nil
}
func (r *Runner) serviceARN(name string) string {
	return "arn:aws:ecs:" + r.cfg.Region + ":" + r.cfg.AccountID + ":service/" + r.clusterName + "/" + name
}
func (r *Runner) verifyService(s *types.Service, project, target string) error {
	name, err := r.name(project)
	if err != nil {
		return err
	}
	if s == nil || aws.ToString(s.ServiceName) != name || aws.ToString(s.ServiceArn) != r.serviceARN(name) ||
		aws.ToString(s.ClusterArn) != r.cfg.ClusterARN || aws.ToString(s.Status) != "ACTIVE" {
		return errors.New("ecs: service identity or status mismatch")
	}
	if err := r.verifyTags(s.Tags, project); err != nil {
		return err
	}
	if s.LaunchType != types.LaunchTypeFargate || s.DeploymentController == nil || s.DeploymentController.Type != types.DeploymentControllerTypeEcs ||
		s.DesiredCount != r.cfg.DesiredCount || len(s.LoadBalancers) != 1 {
		return errors.New("ecs: service deployment configuration mismatch")
	}
	if s.DeploymentConfiguration == nil || s.DeploymentConfiguration.DeploymentCircuitBreaker == nil ||
		!s.DeploymentConfiguration.DeploymentCircuitBreaker.Enable || s.DeploymentConfiguration.DeploymentCircuitBreaker.Rollback ||
		aws.ToInt32(s.DeploymentConfiguration.MinimumHealthyPercent) != minimumHealthyPercent ||
		aws.ToInt32(s.DeploymentConfiguration.MaximumPercent) != maximumRolloutPercent {
		return errors.New("ecs: service circuit breaker or rollout policy mismatch")
	}
	if err := r.verifyServiceNetwork(s, target); err != nil {
		return err
	}
	return r.verifyRevision(project, aws.ToString(s.TaskDefinition))
}

func (r *Runner) verifyServiceNetwork(s *types.Service, target string) error {
	lb := s.LoadBalancers[0]
	if aws.ToString(lb.TargetGroupArn) != target || aws.ToString(lb.ContainerName) != r.cfg.ContainerName ||
		aws.ToInt32(lb.ContainerPort) != r.cfg.ContainerPort || lb.LoadBalancerName != nil {
		return errors.New("ecs: service load balancer mismatch")
	}
	net := s.NetworkConfiguration
	if net == nil || net.AwsvpcConfiguration == nil {
		return errors.New("ecs: missing service network configuration")
	}
	v, want := net.AwsvpcConfiguration, r.network().AwsvpcConfiguration
	if v.AssignPublicIp != want.AssignPublicIp || !sameSet(v.Subnets, want.Subnets) || !sameSet(v.SecurityGroups, want.SecurityGroups) {
		return errors.New("ecs: service network configuration mismatch")
	}
	return nil
}

// EnsureService reconciles routing and verifies an existing service. ECS cannot
// create a service without its first task definition, so creation is deferred
// to Deploy; no placeholder image or revision is ever created.
func (r *Runner) EnsureService(ctx context.Context, project string) error {
	if _, err := r.name(project); err != nil {
		return err
	}
	target, err := r.target(ctx, project, true)
	if err != nil {
		return err
	}
	_, err = r.describe(ctx, project, target)
	return err
}

// CurrentRevision refuses to replace an in-progress or unhealthy service: a
// rollback target must be the exact stable task definition, not a mutable family.
func (r *Runner) CurrentRevision(ctx context.Context, project string) (string, error) {
	if _, err := r.name(project); err != nil {
		return "", err
	}
	target, err := r.target(ctx, project, false)
	if err != nil {
		return "", err
	}
	s, err := r.describe(ctx, project, target)
	if err != nil || s == nil {
		return "", err
	}
	revision := aws.ToString(s.TaskDefinition)
	stable, err := stableService(s, revision)
	if err != nil {
		return "", err
	}
	if !stable {
		return "", errors.New("ecs: existing service is not stable")
	}
	if err := r.verifyRetainedTask(ctx, project, revision); err != nil {
		return "", err
	}
	return revision, nil
}

// verifyRetainedTask proves the exact previous task is owned and ACTIVE before
// replacing a healthy service; INACTIVE tasks can run but cannot be restored.
func (r *Runner) verifyRetainedTask(ctx context.Context, project, revision string) error {
	out, err := r.client.DescribeTaskDefinition(ctx, &awsecs.DescribeTaskDefinitionInput{TaskDefinition: aws.String(revision),
		Include: []types.TaskDefinitionField{types.TaskDefinitionFieldTags}})
	if err != nil {
		return fmt.Errorf("ecs: verify rollback target: %w", err)
	}
	if out == nil || out.TaskDefinition == nil || aws.ToString(out.TaskDefinition.TaskDefinitionArn) != revision {
		return errors.New("ecs: rollback task identity mismatch")
	}
	return r.verifyTask(out.TaskDefinition, out.Tags, project)
}

func (r *Runner) verifyImage(project, image string) error {
	parts := strings.Split(image, "@")
	if len(parts) != 2 {
		return errors.New("ecs: immutable image reference required")
	}
	if err := digest.Validate(parts[1]); err != nil {
		return fmt.Errorf("ecs: %w", err)
	}
	want := r.cfg.AccountID + ".dkr.ecr." + r.cfg.Region + ".amazonaws.com/" + r.cfg.RepositoryPrefix + "/" + project
	if parts[0] != want {
		return errors.New("ecs: image is outside trusted project repository")
	}
	return nil
}
func (r *Runner) task(project, image string, version int) *awsecs.RegisterTaskDefinitionInput {
	name, _ := r.name(project)
	return &awsecs.RegisterTaskDefinitionInput{Family: aws.String(name), Cpu: aws.String("256"), Memory: aws.String("512"),
		NetworkMode: types.NetworkModeAwsvpc, RequiresCompatibilities: []types.Compatibility{types.CompatibilityFargate},
		ExecutionRoleArn: aws.String(r.cfg.ExecutionRoleARN), TaskRoleArn: aws.String(r.cfg.TaskRoleARN),
		RuntimePlatform: &types.RuntimePlatform{CpuArchitecture: types.CPUArchitectureX8664, OperatingSystemFamily: types.OSFamilyLinux},
		Tags:            r.tags(project), ContainerDefinitions: []types.ContainerDefinition{{Name: aws.String(r.cfg.ContainerName), Image: aws.String(image),
			Essential: aws.Bool(true), PortMappings: []types.PortMapping{{ContainerPort: aws.Int32(r.cfg.ContainerPort),
				HostPort: aws.Int32(r.cfg.ContainerPort), Protocol: types.TransportProtocolTcp}},
			Environment: []types.KeyValuePair{{Name: aws.String("APP_VERSION"), Value: aws.String(strconv.Itoa(version))}},
			LogConfiguration: &types.LogConfiguration{LogDriver: types.LogDriverAwslogs, Options: map[string]string{"awslogs-group": r.cfg.LogGroup,
				"awslogs-region": r.cfg.Region, "awslogs-stream-prefix": project}}}}}
}
func (r *Runner) remember(project, revision string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.expected[project] = revision
}
func (r *Runner) verifyDeployableService(ctx context.Context, project string, s *types.Service) error {
	if s != nil {
		stable, err := stableService(s, aws.ToString(s.TaskDefinition))
		if err != nil {
			return err
		}
		if !stable {
			return errors.New("ecs: cannot deploy over unstable service")
		}
		if err := r.verifyRetainedTask(ctx, project, aws.ToString(s.TaskDefinition)); err != nil {
			return err
		}
	}
	return nil
}

// Deploy verifies and registers a task revision, then attaches it to the project service.
func (r *Runner) Deploy(ctx context.Context, project, image string, version int) (string, error) {
	name, err := r.name(project)
	if err != nil {
		return "", err
	}
	if err := r.verifyImage(project, image); err != nil {
		return "", err
	}
	if version < 1 {
		return "", errors.New("ecs: version must be positive")
	}
	target, err := r.target(ctx, project, false)
	if err != nil {
		return "", err
	}
	s, err := r.describe(ctx, project, target)
	if err != nil {
		return "", err
	}
	if err := r.verifyDeployableService(ctx, project, s); err != nil {
		return "", err
	}
	out, err := r.client.RegisterTaskDefinition(ctx, r.task(project, image, version))
	if err != nil {
		return "", fmt.Errorf("ecs: register task definition: %w", err)
	}
	if out == nil || out.TaskDefinition == nil {
		return "", errors.New("ecs: empty task registration response")
	}
	revision := aws.ToString(out.TaskDefinition.TaskDefinitionArn)
	if err := r.verifyRevision(project, revision); err != nil {
		return "", err
	}
	// RegisterTaskDefinition's response contains the complete task definition;
	// verify it before attaching it to the service.
	if err := r.verifyTask(out.TaskDefinition, out.Tags, project); err != nil {
		return revision, err
	}
	if len(out.TaskDefinition.ContainerDefinitions) != 1 || aws.ToString(out.TaskDefinition.ContainerDefinitions[0].Image) != image ||
		aws.ToString(out.TaskDefinition.ContainerDefinitions[0].Environment[0].Value) != strconv.Itoa(version) {
		return revision, errors.New("ecs: registered image or version mismatch")
	}
	r.remember(project, revision)
	if s != nil {
		return revision, r.update(ctx, project, target, revision)
	}
	sum := sha256.Sum256([]byte(r.cfg.ClusterARN + "/" + name + "/" + revision))
	created, err := r.client.CreateService(ctx, &awsecs.CreateServiceInput{Cluster: aws.String(r.cfg.ClusterARN), ServiceName: aws.String(name),
		ClientToken: aws.String(hex.EncodeToString(sum[:16])), TaskDefinition: aws.String(revision), DesiredCount: aws.Int32(r.cfg.DesiredCount),
		LaunchType: types.LaunchTypeFargate, DeploymentController: &types.DeploymentController{Type: types.DeploymentControllerTypeEcs},
		DeploymentConfiguration: &types.DeploymentConfiguration{MinimumHealthyPercent: aws.Int32(minimumHealthyPercent),
			MaximumPercent:           aws.Int32(maximumRolloutPercent),
			DeploymentCircuitBreaker: &types.DeploymentCircuitBreaker{Enable: true, Rollback: false}}, NetworkConfiguration: r.network(),
		LoadBalancers: []types.LoadBalancer{{TargetGroupArn: aws.String(target), ContainerName: aws.String(r.cfg.ContainerName),
			ContainerPort: aws.Int32(r.cfg.ContainerPort)}}, HealthCheckGracePeriodSeconds: aws.Int32(healthCheckGraceSeconds), Tags: r.tags(project),
		PropagateTags: types.PropagateTagsService})
	if err != nil {
		return revision, fmt.Errorf("ecs: create service (may have applied; retry reconciles it): %w", err)
	}
	if created == nil {
		return revision, errors.New("ecs: empty service creation response")
	}
	if err := r.verifyService(created.Service, project, target); err != nil {
		return revision, err
	}
	if aws.ToString(created.Service.TaskDefinition) != revision {
		return revision, errors.New("ecs: created service revision mismatch")
	}
	return revision, nil
}
func (r *Runner) update(ctx context.Context, project, target, revision string) error {
	name, _ := r.name(project)
	out, err := r.client.UpdateService(ctx, &awsecs.UpdateServiceInput{Cluster: aws.String(r.cfg.ClusterARN), Service: aws.String(name),
		TaskDefinition: aws.String(revision)})
	if err != nil {
		return fmt.Errorf("ecs: update service (may have applied): %w", err)
	}
	if out == nil {
		return errors.New("ecs: empty update response")
	}
	// UpdateService responses do not reliably include service tags. Read the
	// service back through DescribeServices (which explicitly requests TAGS)
	// before using ownership metadata to validate the mutation.
	updated, err := r.describe(ctx, project, target)
	if err != nil {
		return err
	}
	if updated == nil || aws.ToString(updated.TaskDefinition) != revision {
		return errors.New("ecs: updated service revision mismatch")
	}
	return nil
}
func stableService(s *types.Service, revision string) (bool, error) {
	if aws.ToString(s.TaskDefinition) != revision {
		return false, errors.New("ecs: service no longer points to expected revision")
	}
	for i := range s.Deployments {
		d := &s.Deployments[i]
		if aws.ToString(d.Status) == "PRIMARY" && d.RolloutState == types.DeploymentRolloutStateFailed {
			return false, fmt.Errorf("ecs: deployment failed: %s", aws.ToString(d.RolloutStateReason))
		}
	}
	if len(s.Deployments) != 1 || s.DesiredCount < 1 || s.RunningCount != s.DesiredCount || s.PendingCount != 0 {
		return false, nil
	}
	d := s.Deployments[0]
	return aws.ToString(d.Status) == "PRIMARY" && aws.ToString(d.TaskDefinition) == revision &&
		d.RolloutState == types.DeploymentRolloutStateCompleted && d.RunningCount == s.DesiredCount && d.PendingCount == 0, nil
}

// WaitStable waits for the project's ECS service to stabilize on the requested revision.
func (r *Runner) WaitStable(ctx context.Context, project string) error {
	if _, err := r.name(project); err != nil {
		return err
	}
	r.mu.Lock()
	revision := r.expected[project]
	r.mu.Unlock()
	if revision == "" {
		return errors.New("ecs: no expected deployment revision")
	}
	return r.wait(ctx, project, revision)
}
func (r *Runner) wait(ctx context.Context, project, revision string) error {
	ctx, cancel := context.WithTimeout(ctx, r.cfg.StabilityTimeout)
	defer cancel()
	target, err := r.target(ctx, project, false)
	if err != nil {
		return err
	}
	for {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("ecs: wait stable: %w", err)
		}
		s, err := r.describe(ctx, project, target)
		if err != nil {
			return err
		}
		if s == nil {
			return errors.New("ecs: service disappeared during rollout")
		}
		stable, err := stableService(s, revision)
		if err != nil {
			return err
		}
		if stable {
			return nil
		}
		timer := time.NewTimer(r.cfg.PollInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return fmt.Errorf("ecs: wait stable: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func (r *Runner) verifyTask(task *types.TaskDefinition, tags []types.Tag, project string) error {
	if task == nil {
		return errors.New("ecs: empty task definition")
	}
	if err := r.verifyRevision(project, aws.ToString(task.TaskDefinitionArn)); err != nil {
		return err
	}
	if err := r.verifyTags(tags, project); err != nil {
		return err
	}
	name, _ := r.name(project)
	if aws.ToString(task.Family) != name || task.Status != types.TaskDefinitionStatusActive || task.NetworkMode != types.NetworkModeAwsvpc ||
		aws.ToString(task.Cpu) != "256" || aws.ToString(task.Memory) != "512" || !slices.Contains(task.RequiresCompatibilities,
		types.CompatibilityFargate) || aws.ToString(task.ExecutionRoleArn) != r.cfg.ExecutionRoleARN ||
		aws.ToString(task.TaskRoleArn) != r.cfg.TaskRoleARN || len(task.ContainerDefinitions) != 1 {
		return errors.New("ecs: task definition configuration mismatch")
	}
	if task.RuntimePlatform == nil || task.RuntimePlatform.CpuArchitecture != types.CPUArchitectureX8664 ||
		task.RuntimePlatform.OperatingSystemFamily != types.OSFamilyLinux {
		return errors.New("ecs: task runtime platform mismatch")
	}
	return r.verifyContainer(task.ContainerDefinitions[0], project)
}

func (r *Runner) verifyContainer(c types.ContainerDefinition, project string) error {
	if c.LogConfiguration == nil || c.LogConfiguration.LogDriver != types.LogDriverAwslogs || len(c.LogConfiguration.Options) != 3 ||
		c.LogConfiguration.Options["awslogs-group"] != r.cfg.LogGroup || c.LogConfiguration.Options["awslogs-region"] != r.cfg.Region ||
		c.LogConfiguration.Options["awslogs-stream-prefix"] != project {
		return errors.New("ecs: task logging configuration mismatch")
	}
	if aws.ToString(c.Name) != r.cfg.ContainerName || !aws.ToBool(c.Essential) {
		return errors.New("ecs: task container mismatch")
	}
	if err := r.verifyImage(project, aws.ToString(c.Image)); err != nil {
		return err
	}
	return r.verifyContainerVersionAndPort(c)
}

func (r *Runner) verifyContainerVersionAndPort(c types.ContainerDefinition) error {
	if len(c.Environment) != 1 || aws.ToString(c.Environment[0].Name) != "APP_VERSION" {
		return errors.New("ecs: task version environment mismatch")
	}
	v := aws.ToString(c.Environment[0].Value)
	n, err := strconv.Atoi(v)
	if err != nil || n < 1 || strconv.Itoa(n) != v {
		return errors.New("ecs: invalid task version")
	}
	if len(c.PortMappings) != 1 || aws.ToInt32(c.PortMappings[0].ContainerPort) != r.cfg.ContainerPort ||
		aws.ToInt32(c.PortMappings[0].HostPort) != r.cfg.ContainerPort || c.PortMappings[0].Protocol != types.TransportProtocolTcp {
		return errors.New("ecs: task port mismatch")
	}
	return nil
}

// Rollback validates the retained task's identity and ownership, updates to the
// exact ARN and waits for that revision (never a silently auto-rolled-back one).
// A bounded internal timeout applies even when the caller uses WithoutCancel.
func (r *Runner) Rollback(ctx context.Context, project, revision string) error {
	if err := r.verifyRevision(project, revision); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, r.cfg.StabilityTimeout)
	defer cancel()
	target, err := r.target(ctx, project, false)
	if err != nil {
		return err
	}
	s, err := r.describe(ctx, project, target)
	if err != nil {
		return err
	}
	if s == nil {
		return errors.New("ecs: cannot roll back missing service")
	}
	out, err := r.client.DescribeTaskDefinition(ctx, &awsecs.DescribeTaskDefinitionInput{TaskDefinition: aws.String(revision),
		Include: []types.TaskDefinitionField{types.TaskDefinitionFieldTags}})
	if err != nil {
		return fmt.Errorf("ecs: describe rollback revision: %w", err)
	}
	if out == nil {
		return errors.New("ecs: empty rollback task response")
	}
	if err := r.verifyTask(out.TaskDefinition, out.Tags, project); err != nil {
		return err
	}
	if aws.ToString(out.TaskDefinition.TaskDefinitionArn) != revision {
		return errors.New("ecs: rollback task response revision mismatch")
	}
	r.remember(project, revision)
	if err := r.update(ctx, project, target, revision); err != nil {
		return err
	}
	return r.wait(ctx, project, revision)
}

// Endpoint returns the public URL for the project.
func (r *Runner) Endpoint(_ context.Context, project string) (string, error) {
	host, err := routing.Hostname(project, r.cfg.BaseDomain)
	if err != nil {
		return "", err
	}
	return r.cfg.EndpointScheme + "://" + host, nil
}

var _ domain.ServiceRunner = (*Runner)(nil)
