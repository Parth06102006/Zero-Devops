package ecs

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsecs "github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

const account = "123456789012"
const region = "us-east-1"
const project = "my-app"
const targetARN = "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/tg-test/1234567890123456"
const oldARN = "arn:aws:ecs:us-east-1:123456789012:task-definition/sandbox-my-app:1"
const newARN = "arn:aws:ecs:us-east-1:123456789012:task-definition/sandbox-my-app:2"

var image = "123456789012.dkr.ecr.us-east-1.amazonaws.com/deployer/my-app@sha256:" + strings.Repeat("a", 64)

func config() Config {
	return Config{AccountID: account, Region: region, ClusterARN: "arn:aws:ecs:us-east-1:123456789012:cluster/sandbox", Namespace: "sandbox", RepositoryPrefix: "deployer", BaseDomain: "apps.example.com", ExecutionRoleARN: "arn:aws:iam::123456789012:role/execution", TaskRoleARN: "arn:aws:iam::123456789012:role/tasks", LogGroup: "/ecs/sandbox", ContainerName: "app", ContainerPort: 8080, Subnets: []string{"subnet-12345678"}, SecurityGroups: []string{"sg-12345678"}, AssignPublicIP: true, DesiredCount: 1, EndpointScheme: "http", PollInterval: time.Millisecond, StabilityTimeout: 50 * time.Millisecond}
}

type fakeIdentity struct {
	calls   int
	account string
	err     error
}

func (f *fakeIdentity) GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error) {
	f.calls++
	id := f.account
	if id == "" {
		id = account
	}
	return &sts.GetCallerIdentityOutput{Account: aws.String(id), Arn: aws.String("arn:aws:sts::" + id + ":assumed-role/deployer/session")}, f.err
}

type fakeRoutes struct {
	ensureCalls, readCalls int
	err                    error
	target                 string
}

func (f *fakeRoutes) arn() string {
	if f.target != "" {
		return f.target
	}
	return targetARN
}
func (f *fakeRoutes) Ensure(context.Context, string) (string, error) {
	f.ensureCalls++
	return f.arn(), f.err
}
func (f *fakeRoutes) TargetGroup(context.Context, string) (string, error) {
	f.readCalls++
	return f.arn(), f.err
}

type fakeECS struct {
	region   string
	service  *types.Service
	calls    []string
	register func(*awsecs.RegisterTaskDefinitionInput) (*awsecs.RegisterTaskDefinitionOutput, error)
	create   func(*awsecs.CreateServiceInput) (*awsecs.CreateServiceOutput, error)
	update   func(*awsecs.UpdateServiceInput) (*awsecs.UpdateServiceOutput, error)
	describe func(*awsecs.DescribeServicesInput) (*awsecs.DescribeServicesOutput, error)
	task     func(*awsecs.DescribeTaskDefinitionInput) (*awsecs.DescribeTaskDefinitionOutput, error)
}

func (f *fakeECS) Options() awsecs.Options { return awsecs.Options{Region: f.region} }
func (f *fakeECS) DescribeServices(_ context.Context, in *awsecs.DescribeServicesInput, _ ...func(*awsecs.Options)) (*awsecs.DescribeServicesOutput, error) {
	f.calls = append(f.calls, "describe")
	if f.describe != nil {
		return f.describe(in)
	}
	if aws.ToString(in.Cluster) != config().ClusterARN || !slices.Equal(in.Services, []string{"sandbox-my-app"}) || !slices.Contains(in.Include, types.ServiceFieldTags) {
		return nil, errors.New("bad describe request")
	}
	if f.service == nil {
		return &awsecs.DescribeServicesOutput{Failures: []types.Failure{{Arn: aws.String("sandbox-my-app"), Reason: aws.String("MISSING")}}}, nil
	}
	return &awsecs.DescribeServicesOutput{Services: []types.Service{*f.service}}, nil
}
func (f *fakeECS) RegisterTaskDefinition(_ context.Context, in *awsecs.RegisterTaskDefinitionInput, _ ...func(*awsecs.Options)) (*awsecs.RegisterTaskDefinitionOutput, error) {
	f.calls = append(f.calls, "register")
	if f.register == nil {
		return nil, errors.New("unexpected register")
	}
	return f.register(in)
}
func (f *fakeECS) CreateService(_ context.Context, in *awsecs.CreateServiceInput, _ ...func(*awsecs.Options)) (*awsecs.CreateServiceOutput, error) {
	f.calls = append(f.calls, "create")
	if f.create == nil {
		return nil, errors.New("unexpected create")
	}
	return f.create(in)
}
func (f *fakeECS) UpdateService(_ context.Context, in *awsecs.UpdateServiceInput, _ ...func(*awsecs.Options)) (*awsecs.UpdateServiceOutput, error) {
	f.calls = append(f.calls, "update")
	if f.update == nil {
		return nil, errors.New("unexpected update")
	}
	return f.update(in)
}
func (f *fakeECS) DescribeTaskDefinition(_ context.Context, in *awsecs.DescribeTaskDefinitionInput, _ ...func(*awsecs.Options)) (*awsecs.DescribeTaskDefinitionOutput, error) {
	f.calls = append(f.calls, "task")
	if f.task == nil {
		return nil, errors.New("unexpected task")
	}
	return f.task(in)
}
func runner(t *testing.T, f *fakeECS, routes *fakeRoutes) *Runner {
	t.Helper()
	f.region = region
	r, err := newWithClients(context.Background(), config(), f, &fakeIdentity{}, routes)
	if err != nil {
		t.Fatal(err)
	}
	return r
}
func service(r *Runner, revision string) *types.Service {
	s := &types.Service{ServiceName: aws.String("sandbox-my-app"), ServiceArn: aws.String(r.serviceARN("sandbox-my-app")), ClusterArn: aws.String(r.cfg.ClusterARN), Status: aws.String("ACTIVE"), TaskDefinition: aws.String(revision), Tags: r.tags(project), LaunchType: types.LaunchTypeFargate, DeploymentController: &types.DeploymentController{Type: types.DeploymentControllerTypeEcs}, DesiredCount: 1, RunningCount: 1, NetworkConfiguration: r.network(), LoadBalancers: []types.LoadBalancer{{TargetGroupArn: aws.String(targetARN), ContainerName: aws.String("app"), ContainerPort: aws.Int32(8080)}}, Deployments: []types.Deployment{{Status: aws.String("PRIMARY"), TaskDefinition: aws.String(revision), RolloutState: types.DeploymentRolloutStateCompleted, RunningCount: 1}}}
	s.DeploymentConfiguration = &types.DeploymentConfiguration{MinimumHealthyPercent: aws.Int32(100), MaximumPercent: aws.Int32(200), DeploymentCircuitBreaker: &types.DeploymentCircuitBreaker{Enable: true, Rollback: false}}
	return s
}
func taskResponse(r *Runner, revision string, version int) *types.TaskDefinition {
	in := r.task(project, image, version)
	return &types.TaskDefinition{TaskDefinitionArn: aws.String(revision), Family: in.Family, Status: types.TaskDefinitionStatusActive, Cpu: in.Cpu, Memory: in.Memory, NetworkMode: in.NetworkMode, RequiresCompatibilities: in.RequiresCompatibilities, ExecutionRoleArn: in.ExecutionRoleArn, TaskRoleArn: in.TaskRoleArn, ContainerDefinitions: in.ContainerDefinitions, RuntimePlatform: in.RuntimePlatform}
}
func registerGood(t *testing.T, r *Runner, f *fakeECS) {
	t.Helper()
	f.register = func(in *awsecs.RegisterTaskDefinitionInput) (*awsecs.RegisterTaskDefinitionOutput, error) {
		if aws.ToString(in.Family) != "sandbox-my-app" || aws.ToString(in.Cpu) != "256" || aws.ToString(in.Memory) != "512" || in.NetworkMode != types.NetworkModeAwsvpc || !slices.Equal(in.RequiresCompatibilities, []types.Compatibility{types.CompatibilityFargate}) {
			t.Fatalf("bad task: %+v", in)
		}
		if len(in.ContainerDefinitions) != 1 || aws.ToString(in.ContainerDefinitions[0].Image) != image || aws.ToString(in.ContainerDefinitions[0].Environment[0].Value) != "42" {
			t.Fatalf("bad task image/version: %+v", in)
		}
		return &awsecs.RegisterTaskDefinitionOutput{TaskDefinition: taskResponse(r, newARN, 42), Tags: r.tags(project)}, nil
	}
}
func updateGood(t *testing.T, r *Runner, f *fakeECS) {
	t.Helper()
	f.update = func(in *awsecs.UpdateServiceInput) (*awsecs.UpdateServiceOutput, error) {
		if aws.ToString(in.Cluster) != r.cfg.ClusterARN || aws.ToString(in.Service) != "sandbox-my-app" {
			t.Fatalf("bad update: %+v", in)
		}
		f.service = service(r, aws.ToString(in.TaskDefinition))
		// The write response can omit tags; the runner must verify via its
		// follow-up DescribeServices call, which requests TAGS explicitly.
		writeResponse := *f.service
		writeResponse.Tags = nil
		return &awsecs.UpdateServiceOutput{Service: &writeResponse}, nil
	}
}

func TestFirstDeploymentHasNoPlaceholder(t *testing.T) {
	f := &fakeECS{}
	routes := &fakeRoutes{}
	r := runner(t, f, routes)
	if err := r.EnsureService(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	if revision, err := r.CurrentRevision(context.Background(), project); err != nil || revision != "" {
		t.Fatalf("first revision %q %v", revision, err)
	}
	if slices.Contains(f.calls, "register") || slices.Contains(f.calls, "create") {
		t.Fatal("created placeholder task/service")
	}
	registerGood(t, r, f)
	f.create = func(in *awsecs.CreateServiceInput) (*awsecs.CreateServiceOutput, error) {
		if aws.ToString(in.TaskDefinition) != newARN || aws.ToInt32(in.DesiredCount) != 1 || in.LaunchType != types.LaunchTypeFargate || in.NetworkConfiguration.AwsvpcConfiguration.AssignPublicIp != types.AssignPublicIpEnabled || aws.ToString(in.LoadBalancers[0].TargetGroupArn) != targetARN || in.DeploymentConfiguration.DeploymentCircuitBreaker.Rollback || !in.DeploymentConfiguration.DeploymentCircuitBreaker.Enable {
			t.Fatalf("bad create: %+v", in)
		}
		if len(aws.ToString(in.ClientToken)) != 32 || r.verifyTags(in.Tags, project) != nil {
			t.Fatal("missing token or ownership")
		}
		f.service = service(r, newARN)
		return &awsecs.CreateServiceOutput{Service: f.service}, nil
	}
	revision, err := r.Deploy(context.Background(), project, image, 42)
	if err != nil || revision != newARN {
		t.Fatalf("deploy: %q %v", revision, err)
	}
	if err := r.WaitStable(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	if routes.ensureCalls != 1 {
		t.Fatalf("routing ensured %d times", routes.ensureCalls)
	}
}
func TestUpdateAndExactRollback(t *testing.T) {
	f := &fakeECS{}
	r := runner(t, f, &fakeRoutes{})
	f.service = service(r, oldARN)
	f.task = func(in *awsecs.DescribeTaskDefinitionInput) (*awsecs.DescribeTaskDefinitionOutput, error) {
		return &awsecs.DescribeTaskDefinitionOutput{TaskDefinition: taskResponse(r, aws.ToString(in.TaskDefinition), 41), Tags: r.tags(project)}, nil
	}
	if got, err := r.CurrentRevision(context.Background(), project); err != nil || got != oldARN {
		t.Fatalf("got %q %v", got, err)
	}
	registerGood(t, r, f)
	updateGood(t, r, f)
	if got, err := r.Deploy(context.Background(), project, image, 42); err != nil || got != newARN {
		t.Fatalf("deploy %q %v", got, err)
	}
	f.task = func(in *awsecs.DescribeTaskDefinitionInput) (*awsecs.DescribeTaskDefinitionOutput, error) {
		if aws.ToString(in.TaskDefinition) != oldARN || !slices.Contains(in.Include, types.TaskDefinitionFieldTags) {
			t.Fatalf("not exact rollback request: %+v", in)
		}
		return &awsecs.DescribeTaskDefinitionOutput{TaskDefinition: taskResponse(r, oldARN, 41), Tags: r.tags(project)}, nil
	}
	if err := r.Rollback(context.Background(), project, oldARN); err != nil {
		t.Fatal(err)
	}
	if aws.ToString(f.service.TaskDefinition) != oldARN {
		t.Fatal("did not restore exact revision")
	}
}
func TestRejectsForeignServicesBeforeMutations(t *testing.T) {
	mutations := []func(*types.Service){
		func(s *types.Service) { s.Tags = nil },
		func(s *types.Service) {
			s.ServiceArn = aws.String("arn:aws:ecs:us-east-1:999999999999:service/sandbox/sandbox-my-app")
		},
		func(s *types.Service) { s.ClusterArn = aws.String("wrong") },
		func(s *types.Service) { s.LoadBalancers[0].TargetGroupArn = aws.String("wrong") },
		func(s *types.Service) {
			s.NetworkConfiguration.AwsvpcConfiguration.SecurityGroups = []string{"sg-99999999"}
		},
		func(s *types.Service) {
			s.TaskDefinition = aws.String("arn:aws:ecs:us-east-1:123456789012:task-definition/sandbox-foreign:1")
		},
		func(s *types.Service) { s.Status = aws.String("INACTIVE") },
	}
	for i, mutate := range mutations {
		f := &fakeECS{}
		r := runner(t, f, &fakeRoutes{})
		f.service = service(r, oldARN)
		mutate(f.service)
		if _, err := r.Deploy(context.Background(), project, image, 42); err == nil {
			t.Fatalf("case %d accepted", i)
		}
		if slices.Contains(f.calls, "register") || slices.Contains(f.calls, "update") {
			t.Fatalf("case %d mutated foreign service", i)
		}
	}
}
func TestRejectsForeignInputsBeforeAWS(t *testing.T) {
	f := &fakeECS{}
	routes := &fakeRoutes{}
	r := runner(t, f, routes)
	for _, ref := range []string{image + ":latest", strings.Replace(image, account, "999999999999", 1), strings.Replace(image, "/my-app@", "/other@", 1), "latest"} {
		if _, err := r.Deploy(context.Background(), project, ref, 42); err == nil {
			t.Fatalf("accepted %q", ref)
		}
	}
	for _, revision := range []string{"sandbox-my-app", strings.Replace(oldARN, account, "999999999999", 1), strings.Replace(oldARN, "my-app", "other", 1), strings.TrimSuffix(oldARN, ":1") + ":latest"} {
		if err := r.Rollback(context.Background(), project, revision); err == nil {
			t.Fatalf("accepted rollback %q", revision)
		}
	}
	if _, err := r.Deploy(context.Background(), "../foreign", image, 42); err == nil {
		t.Fatal("accepted project")
	}
	if len(f.calls) != 0 || routes.ensureCalls != 0 || routes.readCalls != 0 {
		t.Fatalf("invalid inputs made calls: %v", f.calls)
	}
}
func TestWaitRequiresExpectedRevisionAndDetectsFailure(t *testing.T) {
	f := &fakeECS{}
	r := runner(t, f, &fakeRoutes{})
	f.service = service(r, newARN)
	if err := r.WaitStable(context.Background(), project); err == nil {
		t.Fatal("wait without expected revision")
	}
	r.remember(project, newARN)
	f.service.Deployments[0].RolloutState = types.DeploymentRolloutStateFailed
	if err := r.WaitStable(context.Background(), project); err == nil || !strings.Contains(err.Error(), "deployment failed") {
		t.Fatalf("failed deployment: %v", err)
	}
	f.service = service(r, oldARN)
	if err := r.WaitStable(context.Background(), project); err == nil {
		t.Fatal("accepted automatic rollback to old revision")
	}
	f.service = service(r, newARN)
	f.service.PendingCount = 1
	if err := r.WaitStable(context.Background(), project); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("timeout: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if err := r.WaitStable(ctx, project); !errors.Is(err, context.Canceled) {
		t.Fatalf("canceled: %v", err)
	}
}
func TestRollbackRejectsForeignTaskAndPreservesUpdateError(t *testing.T) {
	f := &fakeECS{}
	r := runner(t, f, &fakeRoutes{})
	f.service = service(r, newARN)
	f.task = func(*awsecs.DescribeTaskDefinitionInput) (*awsecs.DescribeTaskDefinitionOutput, error) {
		return &awsecs.DescribeTaskDefinitionOutput{TaskDefinition: taskResponse(r, oldARN, 41)}, nil
	}
	if err := r.Rollback(context.Background(), project, oldARN); err == nil || slices.Contains(f.calls, "update") {
		t.Fatalf("foreign task rollback: %v %v", err, f.calls)
	}
	f.task = func(*awsecs.DescribeTaskDefinitionInput) (*awsecs.DescribeTaskDefinitionOutput, error) {
		return &awsecs.DescribeTaskDefinitionOutput{TaskDefinition: taskResponse(r, oldARN, 41), Tags: r.tags(project)}, nil
	}
	f.update = func(*awsecs.UpdateServiceInput) (*awsecs.UpdateServiceOutput, error) {
		return nil, context.DeadlineExceeded
	}
	if err := r.Rollback(context.Background(), project, oldARN); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("lost update error: %v", err)
	}
}
func TestUncertainCreateReturnsRevisionAndReconcilesExisting(t *testing.T) {
	f := &fakeECS{}
	r := runner(t, f, &fakeRoutes{})
	f.task = func(in *awsecs.DescribeTaskDefinitionInput) (*awsecs.DescribeTaskDefinitionOutput, error) {
		return &awsecs.DescribeTaskDefinitionOutput{TaskDefinition: taskResponse(r, aws.ToString(in.TaskDefinition), 42), Tags: r.tags(project)}, nil
	}
	registerGood(t, r, f)
	f.create = func(*awsecs.CreateServiceInput) (*awsecs.CreateServiceOutput, error) {
		f.service = service(r, newARN)
		return nil, context.DeadlineExceeded
	}
	got, err := r.Deploy(context.Background(), project, image, 42)
	if got != newARN || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("uncertain create: %q %v", got, err)
	}
	if got, err := r.CurrentRevision(context.Background(), project); err != nil || got != newARN {
		t.Fatalf("reconcile %q %v", got, err)
	}
	f.calls = nil
	updateGood(t, r, f)
	if _, err := r.Deploy(context.Background(), project, image, 42); err != nil {
		t.Fatal(err)
	}
	if slices.Contains(f.calls, "create") || !slices.Contains(f.calls, "update") {
		t.Fatalf("did not reconcile: %v", f.calls)
	}
}
func TestNewRejectsWrongIdentityAndClonesConfiguration(t *testing.T) {
	cfg := config()
	f := &fakeECS{region: region}
	id := &fakeIdentity{account: "999999999999"}
	if _, err := newWithClients(context.Background(), cfg, f, id, &fakeRoutes{}); err == nil || len(f.calls) != 0 {
		t.Fatal("accepted wrong identity")
	}
	id = &fakeIdentity{}
	f.region = "us-west-2"
	if _, err := newWithClients(context.Background(), cfg, f, id, &fakeRoutes{}); err == nil || id.calls != 0 {
		t.Fatal("region mismatch called STS")
	}
	f.region = region
	r, err := newWithClients(context.Background(), cfg, f, id, &fakeRoutes{})
	if err != nil {
		t.Fatal(err)
	}
	cfg.Subnets[0] = "subnet-99999999"
	if r.cfg.Subnets[0] != "subnet-12345678" {
		t.Fatal("caller can mutate trusted config")
	}
	if url, err := r.Endpoint(context.Background(), project); err != nil || url != "http://my-app.apps.example.com" {
		t.Fatalf("endpoint %q %v", url, err)
	}
}
