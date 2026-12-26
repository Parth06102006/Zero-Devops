package alb

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/aws/aws-sdk-go-v2/aws"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"Zero_Devops/worker_server/internal/awsdeployment/routing"
)

const listenerARN = "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/sandbox/1111111111111111/2222222222222222"
const lbARN = "arn:aws:elasticloadbalancing:us-east-1:123456789012:loadbalancer/app/sandbox/1111111111111111"
const ruleBase = "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener-rule/app/sandbox/1111111111111111/2222222222222222/"
const project = "my-app"

func config() Config {
	return Config{AccountID: "123456789012", Region: "us-east-1", ListenerARN: listenerARN, VPCID: "vpc-12345678", Namespace: "sandbox", Prefix: "sb", BaseDomain: "apps.example.com", Port: 8080, MinPriority: 100, MaxPriority: 200, MaxAttempts: 3}
}
func targetARN() string {
	name, _ := routing.TargetGroupName("sb", project)
	return "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/" + name + "/3333333333333333"
}
func goodTarget() types.TargetGroup {
	name, _ := routing.TargetGroupName("sb", project)
	return types.TargetGroup{TargetGroupArn: aws.String(targetARN()), TargetGroupName: aws.String(name), VpcId: aws.String("vpc-12345678"), Port: aws.Int32(8080), Protocol: types.ProtocolEnumHttp, ProtocolVersion: aws.String("HTTP1"), TargetType: types.TargetTypeEnumIp, HealthCheckEnabled: aws.Bool(true), HealthCheckProtocol: types.ProtocolEnumHttp, HealthCheckPath: aws.String("/healthz"), HealthCheckPort: aws.String("traffic-port"), Matcher: &types.Matcher{HttpCode: aws.String("200")}}
}
func defaultRule() types.Rule {
	return types.Rule{RuleArn: aws.String(ruleBase + "default"), Priority: aws.String("default"), IsDefault: aws.Bool(true)}
}
func goodRule(priority int) types.Rule {
	return types.Rule{RuleArn: aws.String(ruleBase + strconv.Itoa(priority)), Priority: aws.String(strconv.Itoa(priority)), Conditions: []types.RuleCondition{{Field: aws.String("host-header"), HostHeaderConfig: &types.HostHeaderConditionConfig{Values: []string{"my-app.apps.example.com"}}}}, Actions: []types.Action{{Type: types.ActionTypeEnumForward, TargetGroupArn: aws.String(targetARN())}}}
}

type fakeIdentity struct {
	account string
	calls   int
}

func (f *fakeIdentity) GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error) {
	f.calls++
	id := f.account
	if id == "" {
		id = "123456789012"
	}
	return &sts.GetCallerIdentityOutput{Account: aws.String(id), Arn: aws.String("arn:aws:sts::" + id + ":assumed-role/deployer/session")}, nil
}

type fakeLock struct {
	held  bool
	calls int
	err   error
}

func (f *fakeLock) Lock(_ context.Context, listener string) (func() error, error) {
	f.calls++
	if f.err != nil {
		return nil, f.err
	}
	if listener != listenerARN || f.held {
		return nil, errors.New("invalid lock")
	}
	f.held = true
	return func() error { f.held = false; return nil }, nil
}

type fakeALB struct {
	region       string
	calls        []string
	listeners    func(*elbv2.DescribeListenersInput) (*elbv2.DescribeListenersOutput, error)
	targets      func(*elbv2.DescribeTargetGroupsInput) (*elbv2.DescribeTargetGroupsOutput, error)
	createTarget func(*elbv2.CreateTargetGroupInput) (*elbv2.CreateTargetGroupOutput, error)
	tags         func(*elbv2.DescribeTagsInput) (*elbv2.DescribeTagsOutput, error)
	rules        func(*elbv2.DescribeRulesInput) (*elbv2.DescribeRulesOutput, error)
	createRule   func(*elbv2.CreateRuleInput) (*elbv2.CreateRuleOutput, error)
}

func (f *fakeALB) Options() elbv2.Options { return elbv2.Options{Region: f.region} }
func (f *fakeALB) DescribeListeners(_ context.Context, in *elbv2.DescribeListenersInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeListenersOutput, error) {
	f.calls = append(f.calls, "listeners")
	if f.listeners != nil {
		return f.listeners(in)
	}
	if !slices.Equal(in.ListenerArns, []string{listenerARN}) {
		return nil, errors.New("bad listener input")
	}
	return &elbv2.DescribeListenersOutput{Listeners: []types.Listener{{ListenerArn: aws.String(listenerARN), LoadBalancerArn: aws.String(lbARN), Protocol: types.ProtocolEnumHttp}}}, nil
}
func (f *fakeALB) DescribeTargetGroups(_ context.Context, in *elbv2.DescribeTargetGroupsInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeTargetGroupsOutput, error) {
	f.calls = append(f.calls, "targets")
	if f.targets == nil {
		return nil, errors.New("unexpected target lookup")
	}
	return f.targets(in)
}
func (f *fakeALB) CreateTargetGroup(_ context.Context, in *elbv2.CreateTargetGroupInput, _ ...func(*elbv2.Options)) (*elbv2.CreateTargetGroupOutput, error) {
	f.calls = append(f.calls, "createTarget")
	if f.createTarget == nil {
		return nil, errors.New("unexpected target creation")
	}
	return f.createTarget(in)
}
func (f *fakeALB) DescribeTags(_ context.Context, in *elbv2.DescribeTagsInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeTagsOutput, error) {
	f.calls = append(f.calls, "tags")
	if f.tags == nil {
		return nil, errors.New("unexpected tags")
	}
	return f.tags(in)
}
func (f *fakeALB) DescribeRules(_ context.Context, in *elbv2.DescribeRulesInput, _ ...func(*elbv2.Options)) (*elbv2.DescribeRulesOutput, error) {
	f.calls = append(f.calls, "rules")
	if f.rules == nil {
		return nil, errors.New("unexpected rules")
	}
	return f.rules(in)
}
func (f *fakeALB) CreateRule(_ context.Context, in *elbv2.CreateRuleInput, _ ...func(*elbv2.Options)) (*elbv2.CreateRuleOutput, error) {
	f.calls = append(f.calls, "createRule")
	if f.createRule == nil {
		return nil, errors.New("unexpected rule creation")
	}
	return f.createRule(in)
}
func router(t *testing.T, f *fakeALB, lock *fakeLock) *Router {
	t.Helper()
	f.region = "us-east-1"
	r, err := newWithClients(context.Background(), config(), f, &fakeIdentity{}, lock)
	if err != nil {
		t.Fatal(err)
	}
	f.calls = nil
	return r
}
func ownedTags(r *Router, f *fakeALB) {
	f.tags = func(in *elbv2.DescribeTagsInput) (*elbv2.DescribeTagsOutput, error) {
		return &elbv2.DescribeTagsOutput{TagDescriptions: []types.TagDescription{{ResourceArn: aws.String(in.ResourceArns[0]), Tags: r.tags(project)}}}, nil
	}
}
func existingTarget(f *fakeALB) {
	f.targets = func(in *elbv2.DescribeTargetGroupsInput) (*elbv2.DescribeTargetGroupsOutput, error) {
		name, _ := routing.TargetGroupName("sb", project)
		if !slices.Equal(in.Names, []string{name}) {
			return nil, errors.New("bad target input")
		}
		return &elbv2.DescribeTargetGroupsOutput{TargetGroups: []types.TargetGroup{goodTarget()}}, nil
	}
}
func TestEnsureOwnedTargetAndHostIsIdempotent(t *testing.T) {
	f := &fakeALB{}
	lock := &fakeLock{}
	r := router(t, f, lock)
	ownedTags(r, f)
	existingTarget(f)
	var created *types.Rule
	f.rules = func(*elbv2.DescribeRulesInput) (*elbv2.DescribeRulesOutput, error) {
		if !lock.held {
			t.Fatal("list outside listener lock")
		}
		out := &elbv2.DescribeRulesOutput{Rules: []types.Rule{defaultRule()}}
		if created != nil {
			out.Rules = append(out.Rules, *created)
		}
		return out, nil
	}
	f.createRule = func(in *elbv2.CreateRuleInput) (*elbv2.CreateRuleOutput, error) {
		if !lock.held || aws.ToString(in.ListenerArn) != listenerARN || aws.ToInt32(in.Priority) != 100 || aws.ToString(in.Actions[0].TargetGroupArn) != targetARN() || in.Conditions[0].HostHeaderConfig.Values[0] != "my-app.apps.example.com" {
			t.Fatalf("bad rule request: %+v", in)
		}
		tags := in.Tags
		if len(tags) != 2 || aws.ToString(tags[0].Value) != project || aws.ToString(tags[1].Value) != "sandbox" {
			t.Fatal("missing ownership")
		}
		rule := goodRule(100)
		created = &rule
		return &elbv2.CreateRuleOutput{Rules: []types.Rule{rule}}, nil
	}
	for range 2 {
		got, err := r.Ensure(context.Background(), project)
		if err != nil || got != targetARN() {
			t.Fatalf("ensure %q %v", got, err)
		}
	}
	if lock.calls != 2 || lock.held {
		t.Fatal("lock not used or released")
	}
	count := 0
	for _, call := range f.calls {
		if call == "createRule" {
			count++
		}
	}
	if count != 1 {
		t.Fatalf("created %d rules", count)
	}
}
func TestCreateTargetAndCreationRace(t *testing.T) {
	for _, race := range []bool{false, true} {
		f := &fakeALB{}
		r := router(t, f, &fakeLock{})
		ownedTags(r, f)
		lookups := 0
		f.targets = func(*elbv2.DescribeTargetGroupsInput) (*elbv2.DescribeTargetGroupsOutput, error) {
			lookups++
			if lookups == 1 {
				return nil, &types.TargetGroupNotFoundException{}
			}
			return &elbv2.DescribeTargetGroupsOutput{TargetGroups: []types.TargetGroup{goodTarget()}}, nil
		}
		f.createTarget = func(in *elbv2.CreateTargetGroupInput) (*elbv2.CreateTargetGroupOutput, error) {
			if aws.ToString(in.VpcId) != "vpc-12345678" || in.TargetType != types.TargetTypeEnumIp || in.Protocol != types.ProtocolEnumHttp || aws.ToInt32(in.Port) != 8080 || aws.ToString(in.HealthCheckPath) != "/healthz" || len(in.Tags) != 2 {
				t.Fatalf("bad target creation: %+v", in)
			}
			if race {
				return nil, &types.DuplicateTargetGroupNameException{}
			}
			return &elbv2.CreateTargetGroupOutput{TargetGroups: []types.TargetGroup{goodTarget()}}, nil
		}
		got, err := r.target(context.Background(), project, true)
		if err != nil || got != targetARN() {
			t.Fatalf("race=%v %q %v", race, got, err)
		}
		if race && lookups != 2 {
			t.Fatal("race not re-read")
		}
	}
}
func TestRejectsForeignTargetBeforeRuleMutation(t *testing.T) {
	for i, mutate := range []func(*types.TargetGroup){func(tg *types.TargetGroup) { tg.VpcId = aws.String("vpc-99999999") }, func(tg *types.TargetGroup) { tg.TargetType = types.TargetTypeEnumInstance }, func(tg *types.TargetGroup) {
		tg.TargetGroupArn = aws.String(strings.Replace(targetARN(), "123456789012", "999999999999", 1))
	}, func(tg *types.TargetGroup) { tg.HealthCheckPath = aws.String("/other") }, func(tg *types.TargetGroup) { tg.LoadBalancerArns = []string{"foreign"} }} {
		f := &fakeALB{}
		r := router(t, f, &fakeLock{})
		ownedTags(r, f)
		tg := goodTarget()
		mutate(&tg)
		f.targets = func(*elbv2.DescribeTargetGroupsInput) (*elbv2.DescribeTargetGroupsOutput, error) {
			return &elbv2.DescribeTargetGroupsOutput{TargetGroups: []types.TargetGroup{tg}}, nil
		}
		if _, err := r.Ensure(context.Background(), project); err == nil {
			t.Fatalf("case %d accepted", i)
		}
		if slices.Contains(f.calls, "createRule") || slices.Contains(f.calls, "rules") {
			t.Fatal("foreign target mutated routing")
		}
	}
	f := &fakeALB{}
	r := router(t, f, &fakeLock{})
	existingTarget(f)
	f.tags = func(in *elbv2.DescribeTagsInput) (*elbv2.DescribeTagsOutput, error) {
		return &elbv2.DescribeTagsOutput{TagDescriptions: []types.TagDescription{{ResourceArn: aws.String(in.ResourceArns[0]), Tags: []types.Tag{{Key: aws.String(ownerKey), Value: aws.String("foreign")}, {Key: aws.String(namespaceKey), Value: aws.String("sandbox")}}}}}, nil
	}
	if _, err := r.TargetGroup(context.Background(), project); err == nil {
		t.Fatal("accepted name without matching ownership")
	}
}
func TestListRulesPaginationAndForeignPathPriorities(t *testing.T) {
	f := &fakeALB{}
	r := router(t, f, &fakeLock{})
	ownedTags(r, f)
	f.rules = func(in *elbv2.DescribeRulesInput) (*elbv2.DescribeRulesOutput, error) {
		if aws.ToString(in.ListenerArn) != listenerARN {
			t.Fatal("wrong listener")
		}
		if in.Marker == nil {
			return &elbv2.DescribeRulesOutput{Rules: []types.Rule{defaultRule()}, NextMarker: aws.String("page2")}, nil
		}
		if aws.ToString(in.Marker) != "page2" {
			t.Fatal("wrong marker")
		}
		path := types.Rule{RuleArn: aws.String(ruleBase + "path"), Priority: aws.String("102"), Conditions: []types.RuleCondition{{Field: aws.String("path-pattern"), Values: []string{"/*"}}}}
		return &elbv2.DescribeRulesOutput{Rules: []types.Rule{goodRule(101), path}}, nil
	}
	f.tags = func(in *elbv2.DescribeTagsInput) (*elbv2.DescribeTagsOutput, error) {
		tags := r.tags(project)
		if strings.HasSuffix(in.ResourceArns[0], "path") {
			tags = nil
		}
		return &elbv2.DescribeTagsOutput{TagDescriptions: []types.TagDescription{{ResourceArn: aws.String(in.ResourceArns[0]), Tags: tags}}}, nil
	}
	rules, err := r.ListRules(context.Background())
	if err != nil || len(rules) != 2 {
		t.Fatalf("list %v %v", rules, err)
	}
	if rules[0].Project != project || rules[0].TargetGroup != targetARN() || rules[1].Priority != 102 || rules[1].Host != "" {
		t.Fatalf("bad model: %+v", rules)
	}
}
func TestListFailsClosedOnUnmodelledHostsAndOwnedActions(t *testing.T) {
	for i, mutate := range []func(*types.Rule){
		func(r *types.Rule) { r.Conditions[0].HostHeaderConfig.Values = []string{"*.apps.example.com"} },
		func(r *types.Rule) {
			r.Conditions[0].HostHeaderConfig.Values = []string{"my-app.apps.example.com", "other.apps.example.com"}
		},
		func(r *types.Rule) { r.Conditions[0].HostHeaderConfig.RegexValues = []string{".*"} },
		func(r *types.Rule) {
			r.Conditions = append(r.Conditions, types.RuleCondition{Field: aws.String("path-pattern"), Values: []string{"/admin"}})
		},
		func(r *types.Rule) { r.Actions[0].Type = types.ActionTypeEnumRedirect },
		func(r *types.Rule) { r.Actions[0].TargetGroupArn = aws.String("foreign") },
		func(r *types.Rule) {
			r.RuleArn = aws.String(strings.Replace(ruleBase, "2222222222222222", "9999999999999999", 1) + "100")
		},
	} {
		f := &fakeALB{}
		r := router(t, f, &fakeLock{})
		ownedTags(r, f)
		rule := goodRule(100)
		mutate(&rule)
		f.rules = func(*elbv2.DescribeRulesInput) (*elbv2.DescribeRulesOutput, error) {
			return &elbv2.DescribeRulesOutput{Rules: []types.Rule{defaultRule(), rule}}, nil
		}
		if _, err := r.ListRules(context.Background()); err == nil {
			t.Fatalf("case %d accepted", i)
		}
	}
}
func TestRepeatedPaginationAndMissingDefaultFail(t *testing.T) {
	f := &fakeALB{}
	r := router(t, f, &fakeLock{})
	f.rules = func(*elbv2.DescribeRulesInput) (*elbv2.DescribeRulesOutput, error) {
		return &elbv2.DescribeRulesOutput{NextMarker: aws.String("loop")}, nil
	}
	if _, err := r.ListRules(context.Background()); !errors.Is(err, routing.ErrIncompleteRules) {
		t.Fatalf("marker loop: %v", err)
	}
	f.rules = func(*elbv2.DescribeRulesInput) (*elbv2.DescribeRulesOutput, error) {
		return &elbv2.DescribeRulesOutput{}, nil
	}
	if _, err := r.ListRules(context.Background()); !errors.Is(err, routing.ErrIncompleteRules) {
		t.Fatalf("missing default: %v", err)
	}
}
func TestPriorityConflictRetriesAgainstCompleteView(t *testing.T) {
	f := &fakeALB{}
	lock := &fakeLock{}
	r := router(t, f, lock)
	ownedTags(r, f)
	existingTarget(f)
	conflicted := false
	f.rules = func(*elbv2.DescribeRulesInput) (*elbv2.DescribeRulesOutput, error) {
		if !lock.held {
			t.Fatal("lock missing")
		}
		rules := []types.Rule{defaultRule()}
		if conflicted {
			rules = append(rules, types.Rule{RuleArn: aws.String(ruleBase + "foreign"), Priority: aws.String("100"), Conditions: []types.RuleCondition{{Field: aws.String("host-header"), HostHeaderConfig: &types.HostHeaderConditionConfig{Values: []string{"other.apps.example.com"}}}}})
		}
		return &elbv2.DescribeRulesOutput{Rules: rules}, nil
	}
	f.tags = func(in *elbv2.DescribeTagsInput) (*elbv2.DescribeTagsOutput, error) {
		tags := r.tags(project)
		if strings.HasSuffix(in.ResourceArns[0], "foreign") {
			tags = nil
		}
		return &elbv2.DescribeTagsOutput{TagDescriptions: []types.TagDescription{{ResourceArn: aws.String(in.ResourceArns[0]), Tags: tags}}}, nil
	}
	f.createRule = func(in *elbv2.CreateRuleInput) (*elbv2.CreateRuleOutput, error) {
		if !conflicted {
			conflicted = true
			return nil, &types.PriorityInUseException{}
		}
		if aws.ToInt32(in.Priority) != 101 || !lock.held {
			t.Fatal("did not retry under lock at new priority")
		}
		return &elbv2.CreateRuleOutput{Rules: []types.Rule{goodRule(101)}}, nil
	}
	if _, err := r.Ensure(context.Background(), project); err != nil {
		t.Fatal(err)
	}
	if lock.calls != 1 || lock.held {
		t.Fatal("lock not held through retries/released")
	}
}
func TestLockFailurePreventsRuleCalls(t *testing.T) {
	f := &fakeALB{}
	lock := &fakeLock{err: errors.New("lease unavailable")}
	r := router(t, f, lock)
	ownedTags(r, f)
	existingTarget(f)
	if _, err := r.Ensure(context.Background(), project); !errors.Is(err, routing.ErrHostLock) {
		t.Fatalf("lock: %v", err)
	}
	if slices.Contains(f.calls, "rules") || slices.Contains(f.calls, "createRule") {
		t.Fatal("rule access outside lock")
	}
}
func TestNewFailsClosed(t *testing.T) {
	f := &fakeALB{region: "us-east-1"}
	id := &fakeIdentity{account: "999999999999"}
	if _, err := newWithClients(context.Background(), config(), f, id, &fakeLock{}); err == nil || len(f.calls) != 0 {
		t.Fatal("wrong account accepted/called ALB")
	}
	id = &fakeIdentity{}
	f.region = "us-west-2"
	if _, err := newWithClients(context.Background(), config(), f, id, &fakeLock{}); err == nil || id.calls != 0 {
		t.Fatal("region mismatch called STS")
	}
	f.region = "us-east-1"
	if _, err := newWithClients(context.Background(), config(), f, id, nil); err == nil {
		t.Fatal("missing lock accepted")
	}
	f.listeners = func(*elbv2.DescribeListenersInput) (*elbv2.DescribeListenersOutput, error) {
		return &elbv2.DescribeListenersOutput{Listeners: []types.Listener{{ListenerArn: aws.String(listenerARN), LoadBalancerArn: aws.String("foreign"), Protocol: types.ProtocolEnumHttp}}}, nil
	}
	if _, err := newWithClients(context.Background(), config(), f, id, &fakeLock{}); err == nil {
		t.Fatal("wrong listener metadata accepted")
	}
}
