// Package alb implements the verified target-group and host-rule routing used
// by the ECS adapter. It requires distributed listener-wide coordination.
package alb

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"Zero_Devops/worker_server/internal/awsdeployment/routing"
)

const elbService = "elasticloadbalancing"

const awsPartition = "aws"

const ownerKey = "deployer:project"
const namespaceKey = "deployer:namespace"

type api interface {
	Options() elbv2.Options
	DescribeListeners(context.Context, *elbv2.DescribeListenersInput, ...func(*elbv2.Options)) (*elbv2.DescribeListenersOutput, error)
	DescribeTargetGroups(context.Context, *elbv2.DescribeTargetGroupsInput, ...func(*elbv2.Options)) (*elbv2.DescribeTargetGroupsOutput, error)
	CreateTargetGroup(context.Context, *elbv2.CreateTargetGroupInput, ...func(*elbv2.Options)) (*elbv2.CreateTargetGroupOutput, error)
	DescribeTags(context.Context, *elbv2.DescribeTagsInput, ...func(*elbv2.Options)) (*elbv2.DescribeTagsOutput, error)
	DescribeRules(context.Context, *elbv2.DescribeRulesInput, ...func(*elbv2.Options)) (*elbv2.DescribeRulesOutput, error)
	CreateRule(context.Context, *elbv2.CreateRuleInput, ...func(*elbv2.Options)) (*elbv2.CreateRuleOutput, error)
}
type identityAPI interface {
	GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error)
}

// Config identifies an approved commercial-AWS shared listener and VPC.
// Namespace must match the ECS adapter; Prefix is the short target-group prefix.
type Config struct {
	AccountID, Region, ListenerARN, VPCID string
	Namespace, Prefix, BaseDomain         string
	EndpointURL                           string
	Port                                  int32
	MinPriority, MaxPriority, MaxAttempts int
}

// Router manages project routing rules on a shared ALB listener.
type Router struct {
	client    api
	cfg       Config
	lbARN     string
	allocator *routing.PriorityAllocator
}

var vpcID = regexp.MustCompile(`^vpc-(?:[a-f0-9]{8}|[a-f0-9]{17})$`)

// New checks caller identity and listener metadata. This makes read-only AWS
// calls; no resources are changed during construction. A production lock must
// hold distributed mutual exclusion throughout ListRules/CreateRule/retries.
func New(ctx context.Context, cfg Config, sdk aws.Config, lock routing.HostLock) (*Router, error) {
	endpoint := func(o *elbv2.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	}
	stsEndpoint := func(o *sts.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	}
	return newWithClients(ctx, cfg, elbv2.NewFromConfig(sdk, endpoint), sts.NewFromConfig(sdk, stsEndpoint), lock)
}
func newWithClients(ctx context.Context, cfg Config, client api, identity identityAPI, lock routing.HostLock) (*Router, error) {
	if client == nil || identity == nil || lock == nil {
		return nil, errors.New("alb: clients and distributed listener lock are required")
	}
	loadBalancerARN, err := listenerLoadBalancerARN(cfg)
	if err != nil {
		return nil, err
	}
	if err := validateRouterConfig(cfg, client.Options().Region); err != nil {
		return nil, err
	}
	r := &Router{client: client, cfg: cfg,
		lbARN: loadBalancerARN}
	r.allocator, err = routing.NewPriorityAllocator(r, cfg.ListenerARN, lock, cfg.MinPriority, cfg.MaxPriority, cfg.MaxAttempts)
	if err != nil {
		return nil, err
	}
	if err := verifyCaller(ctx, identity, cfg.AccountID); err != nil {
		return nil, err
	}
	listeners, err := client.DescribeListeners(ctx, &elbv2.DescribeListenersInput{ListenerArns: []string{cfg.ListenerARN}})
	if err != nil {
		return nil, fmt.Errorf("alb: describe trusted listener: %w", err)
	}
	if listeners == nil || len(listeners.Listeners) != 1 || aws.ToString(listeners.NextMarker) != "" {
		return nil, errors.New("alb: unexpected listener response")
	}
	l := listeners.Listeners[0]
	if aws.ToString(l.ListenerArn) != cfg.ListenerARN || aws.ToString(l.LoadBalancerArn) != r.lbARN || (l.Protocol != types.ProtocolEnumHttp &&
		l.Protocol != types.ProtocolEnumHttps) {
		return nil, errors.New("alb: listener identity or protocol mismatch")
	}
	return r, nil
}
func validateRouterConfig(cfg Config, clientRegion string) error {
	if len(cfg.AccountID) != 12 || strings.Trim(cfg.AccountID, "0123456789") != "" || cfg.Region == "" || strings.HasPrefix(cfg.Region, "cn-") ||
		strings.HasPrefix(cfg.Region, "us-gov-") || clientRegion != cfg.Region || !vpcID.MatchString(cfg.VPCID) ||
		!routing.ValidNamespace(cfg.Namespace) || cfg.Port < 1 || cfg.Port > 65535 {
		return errors.New("alb: invalid account, region, VPC, namespace or port")
	}
	if _, err := routing.TargetGroupName(cfg.Prefix, "probe-app"); err != nil {
		return err
	}
	if err := routing.ValidateHostNamespace(cfg.BaseDomain); err != nil {
		return err
	}
	return nil
}

func verifyCaller(ctx context.Context, identity identityAPI, accountID string) error {
	out, err := identity.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return fmt.Errorf("alb: verify caller identity: %w", err)
	}
	if out == nil || aws.ToString(out.Account) != accountID {
		return errors.New("alb: caller account mismatch")
	}
	caller, err := arn.Parse(aws.ToString(out.Arn))
	if err != nil || caller.Partition != awsPartition || caller.AccountID != accountID || (caller.Service != "sts" && caller.Service != "iam") {
		return errors.New("alb: caller ARN mismatch")
	}
	return nil
}

func listenerLoadBalancerARN(cfg Config) (string, error) {
	id, err := arn.Parse(cfg.ListenerARN)
	parts := strings.Split(id.Resource, "/")
	if err != nil || id.Partition != awsPartition || id.Service != elbService || id.AccountID != cfg.AccountID || id.Region != cfg.Region ||
		len(parts) != 5 || parts[0] != "listener" || parts[1] != "app" || parts[2] == "" || parts[3] == "" || parts[4] == "" {
		return "", errors.New("alb: invalid trusted application listener ARN")
	}
	return "arn:aws:elasticloadbalancing:" + cfg.Region + ":" + cfg.AccountID + ":loadbalancer/app/" + parts[2] + "/" + parts[3], nil
}

func (r *Router) tags(project string) []types.Tag {
	return []types.Tag{{Key: aws.String(ownerKey), Value: aws.String(project)}, {Key: aws.String(namespaceKey), Value: aws.String(r.cfg.Namespace)}}
}
func (r *Router) readTags(ctx context.Context, resource string) (map[string]string, error) {
	out, err := r.client.DescribeTags(ctx, &elbv2.DescribeTagsInput{ResourceArns: []string{resource}})
	if err != nil {
		return nil, fmt.Errorf("alb: describe ownership tags: %w", err)
	}
	if out == nil || len(out.TagDescriptions) != 1 || aws.ToString(out.TagDescriptions[0].ResourceArn) != resource {
		return nil, errors.New("alb: unexpected ownership tag response")
	}
	tags := map[string]string{}
	for _, t := range out.TagDescriptions[0].Tags {
		key := aws.ToString(t.Key)
		if _, duplicate := tags[key]; duplicate {
			return nil, errors.New("alb: duplicate tag key")
		}
		tags[key] = aws.ToString(t.Value)
	}
	return tags, nil
}
func (r *Router) targetARN(project, target string) error {
	name, err := routing.TargetGroupName(r.cfg.Prefix, project)
	if err != nil {
		return err
	}
	id, err := arn.Parse(target)
	parts := strings.Split(id.Resource, "/")
	if err != nil || id.Partition != awsPartition || id.Service != elbService || id.Region != r.cfg.Region || id.AccountID != r.cfg.AccountID ||
		len(parts) != 3 || parts[0] != "targetgroup" || parts[1] != name || parts[2] == "" {
		return errors.New("alb: target group ARN identity mismatch")
	}
	return nil
}
func (r *Router) verifyTarget(ctx context.Context, project string, tg *types.TargetGroup) (string, error) {
	if tg == nil {
		return "", errors.New("alb: empty target group")
	}
	target := aws.ToString(tg.TargetGroupArn)
	if err := r.targetARN(project, target); err != nil {
		return "", err
	}
	tags, err := r.readTags(ctx, target)
	if err != nil {
		return "", err
	}
	if tags[namespaceKey] != r.cfg.Namespace {
		return "", errors.New("alb: target group namespace mismatch")
	}
	if err := routing.VerifyTargetGroupOwnership(r.cfg.Prefix, project, routing.TargetGroupIdentity{Name: aws.ToString(tg.TargetGroupName),
		ProjectTag: tags[ownerKey]}); err != nil {
		return "", err
	}
	if aws.ToString(tg.VpcId) != r.cfg.VPCID || tg.TargetType != types.TargetTypeEnumIp || tg.Protocol != types.ProtocolEnumHttp ||
		aws.ToInt32(tg.Port) != r.cfg.Port || aws.ToString(tg.ProtocolVersion) != "HTTP1" || !aws.ToBool(tg.HealthCheckEnabled) ||
		tg.HealthCheckProtocol != types.ProtocolEnumHttp || aws.ToString(tg.HealthCheckPath) != "/healthz" ||
		aws.ToString(tg.HealthCheckPort) != "traffic-port" || tg.Matcher == nil || aws.ToString(tg.Matcher.HttpCode) != "200" {
		return "", errors.New("alb: target group network or health check mismatch")
	}
	for _, lb := range tg.LoadBalancerArns {
		if lb != r.lbARN {
			return "", errors.New("alb: target group belongs to a different load balancer")
		}
	}
	return target, nil
}
func (r *Router) target(ctx context.Context, project string, create bool) (string, error) {
	name, err := routing.TargetGroupName(r.cfg.Prefix, project)
	if err != nil {
		return "", err
	}
	out, err := r.client.DescribeTargetGroups(ctx, &elbv2.DescribeTargetGroupsInput{Names: []string{name}})
	if err != nil {
		var missing *types.TargetGroupNotFoundException
		if !create || !errors.As(err, &missing) {
			return "", fmt.Errorf("alb: describe target group: %w", err)
		}
		created, err := r.client.CreateTargetGroup(ctx, &elbv2.CreateTargetGroupInput{Name: aws.String(name), VpcId: aws.String(r.cfg.VPCID),
			Port: aws.Int32(r.cfg.Port), Protocol: types.ProtocolEnumHttp, ProtocolVersion: aws.String("HTTP1"), TargetType: types.TargetTypeEnumIp,
			HealthCheckEnabled: aws.Bool(true), HealthCheckPath: aws.String("/healthz"), HealthCheckPort: aws.String("traffic-port"),
			HealthCheckProtocol: types.ProtocolEnumHttp, Matcher: &types.Matcher{HttpCode: aws.String("200")}, Tags: r.tags(project)})
		if err == nil {
			if created == nil || len(created.TargetGroups) != 1 {
				return "", errors.New("alb: unexpected target group creation response")
			}
			return r.verifyTarget(ctx, project, &created.TargetGroups[0])
		}
		var duplicate *types.DuplicateTargetGroupNameException
		if !errors.As(err, &duplicate) {
			return "", fmt.Errorf("alb: create target group (may have applied): %w", err)
		}
		out, err = r.client.DescribeTargetGroups(ctx, &elbv2.DescribeTargetGroupsInput{Names: []string{name}})
		if err != nil {
			return "", fmt.Errorf("alb: re-read target group after race: %w", err)
		}
	}
	if out == nil || len(out.TargetGroups) != 1 || aws.ToString(out.NextMarker) != "" {
		return "", errors.New("alb: unexpected target group response")
	}
	return r.verifyTarget(ctx, project, &out.TargetGroups[0])
}

// Ensure creates/reconciles the owned target group and exact host rule. A
// partially created target group remains tagged and is reconciled on retry.
func (r *Router) Ensure(ctx context.Context, project string) (string, error) {
	host, err := routing.Hostname(project, r.cfg.BaseDomain)
	if err != nil {
		return "", err
	}
	if err := routing.ValidateALBHostname(host); err != nil {
		return "", err
	}
	target, err := r.target(ctx, project, true)
	if err != nil {
		return "", err
	}
	if _, err := r.allocator.EnsureRule(ctx, project, host, target); err != nil {
		return "", err
	}
	return target, nil
}

// TargetGroup is a read-only lookup used by the ECS adapter before mutations.
func (r *Router) TargetGroup(ctx context.Context, project string) (string, error) {
	return r.target(ctx, project, false)
}
func (r *Router) verifyRuleARN(resource string) error {
	id, err := arn.Parse(resource)
	listener, _ := arn.Parse(r.cfg.ListenerARN)
	prefix := strings.Replace(listener.Resource, "listener/", "listener-rule/", 1) + "/"
	if err != nil || id.Partition != awsPartition || id.Service != elbService || id.AccountID != r.cfg.AccountID || id.Region != r.cfg.Region ||
		!strings.HasPrefix(id.Resource, prefix) || strings.TrimPrefix(id.Resource, prefix) == "" || strings.Contains(strings.TrimPrefix(id.Resource, prefix), "/") {
		return errors.New("alb: rule ARN is outside trusted listener")
	}
	return nil
}
func hostValue(rule types.Rule) (string, error) {
	var host string
	for _, c := range rule.Conditions {
		if aws.ToString(c.Field) != "host-header" {
			continue
		}
		values := c.Values
		if c.HostHeaderConfig != nil {
			if len(c.HostHeaderConfig.RegexValues) > 0 {
				return "", errors.New("alb: regex host rule cannot be safely modeled")
			}
			if len(values) > 0 && (len(c.HostHeaderConfig.Values) != len(values) || strings.Join(values, "\x00") != strings.Join(c.HostHeaderConfig.Values, "\x00")) {
				return "", errors.New("alb: inconsistent host conditions")
			}
			values = c.HostHeaderConfig.Values
		}
		if host != "" || len(values) != 1 {
			return "", errors.New("alb: multiple host conditions cannot be safely modeled")
		}
		host = values[0]
		if err := routing.ValidateHostname(host); err != nil {
			return "", fmt.Errorf("alb: wildcard or invalid host rule cannot be safely modeled: %w", err)
		}
	}
	return host, nil
}
func forwardTarget(rule types.Rule) (string, error) {
	if len(rule.Actions) != 1 || rule.Actions[0].Type != types.ActionTypeEnumForward || len(rule.Transforms) != 0 {
		return "", errors.New("alb: owned rule action or transform mismatch")
	}
	a := rule.Actions[0]
	target := aws.ToString(a.TargetGroupArn)
	if a.ForwardConfig != nil {
		if len(a.ForwardConfig.TargetGroups) != 1 || (a.ForwardConfig.TargetGroupStickinessConfig != nil &&
			aws.ToBool(a.ForwardConfig.TargetGroupStickinessConfig.Enabled)) {
			return "", errors.New("alb: owned rule weighted or sticky forwarding mismatch")
		}
		group := a.ForwardConfig.TargetGroups[0]
		if group.Weight != nil && aws.ToInt32(group.Weight) != 1 {
			return "", errors.New("alb: owned forwarding weight mismatch")
		}
		if target != "" && target != aws.ToString(group.TargetGroupArn) {
			return "", errors.New("alb: inconsistent forwarding target")
		}
		target = aws.ToString(group.TargetGroupArn)
	}
	if target == "" {
		return "", errors.New("alb: owned rule has no target")
	}
	return target, nil
}

// ListRules follows all pages, validates identities and fails closed on complex
// host conditions (including foreign wildcards) that the pure allocator cannot
// safely model. Foreign path-only rules still consume their priorities.
func (r *Router) ListRules(ctx context.Context) ([]routing.Rule, error) {
	var rules []routing.Rule
	var marker *string
	seenMarkers := map[string]bool{}
	seenARNs := map[string]bool{}
	defaultSeen := false
	for {
		out, err := r.client.DescribeRules(ctx, &elbv2.DescribeRulesInput{ListenerArn: aws.String(r.cfg.ListenerARN), Marker: marker})
		if err != nil {
			return nil, fmt.Errorf("alb: list listener rules: %w", err)
		}
		if out == nil {
			return nil, errors.New("alb: empty rule list response")
		}
		for _, rule := range out.Rules {
			resource := aws.ToString(rule.RuleArn)
			if err := r.verifyRuleARN(resource); err != nil {
				return nil, err
			}
			if seenARNs[resource] {
				return nil, fmt.Errorf("%w: repeated rule ARN", routing.ErrIncompleteRules)
			}
			seenARNs[resource] = true
			if aws.ToBool(rule.IsDefault) {
				if defaultSeen || aws.ToString(rule.Priority) != "default" {
					return nil, fmt.Errorf("%w: inconsistent default rule", routing.ErrIncompleteRules)
				}
				defaultSeen = true
				continue
			}
			record, err := r.inspectRule(ctx, rule, resource)
			if err != nil {
				return nil, err
			}
			rules = append(rules, record)
		}
		next := aws.ToString(out.NextMarker)
		if next == "" {
			break
		}
		if seenMarkers[next] {
			return nil, fmt.Errorf("%w: repeated pagination marker", routing.ErrIncompleteRules)
		}
		seenMarkers[next] = true
		marker = aws.String(next)
	}
	if !defaultSeen {
		return nil, fmt.Errorf("%w: default rule missing", routing.ErrIncompleteRules)
	}
	return rules, nil
}

func (r *Router) inspectRule(ctx context.Context, rule types.Rule, resource string) (routing.Rule, error) {
	priority, err := strconv.Atoi(aws.ToString(rule.Priority))
	if err != nil || strconv.Itoa(priority) != aws.ToString(rule.Priority) || priority < 1 || priority > 50000 {
		return routing.Rule{}, fmt.Errorf("%w: invalid rule priority", routing.ErrIncompleteRules)
	}
	host, err := hostValue(rule)
	if err != nil {
		return routing.Rule{}, err
	}
	tags, err := r.readTags(ctx, resource)
	if err != nil {
		return routing.Rule{}, err
	}
	record := routing.Rule{Priority: priority, Host: host}
	if tags[namespaceKey] == r.cfg.Namespace && tags[ownerKey] != "" {
		record.Project = tags[ownerKey]
		if len(rule.Conditions) != 1 || host == "" {
			return routing.Rule{}, errors.New("alb: owned rule has additional or missing conditions")
		}
		if err := routing.VerifyHostname(record.Project, r.cfg.BaseDomain, host); err != nil {
			return routing.Rule{}, err
		}
		record.TargetGroup, err = forwardTarget(rule)
		if err != nil {
			return routing.Rule{}, err
		}
		if err := r.targetARN(record.Project, record.TargetGroup); err != nil {
			return routing.Rule{}, err
		}
	}
	return record, nil
}

// CreateRule is called only inside the allocator's distributed lock. ALB itself
// permits duplicate hosts: host uniqueness is supplied by that critical section.
func (r *Router) CreateRule(ctx context.Context, priority int, host, project, target string) error {
	if priority < routing.MinListenerPriority || priority > routing.MaxListenerPriority {
		return routing.ErrInvalidPriorityRange
	}
	return r.createRule(ctx, int32(priority), host, project, target)
}

func (r *Router) createRule(ctx context.Context, priority int32, host, project, target string) error {
	if int(priority) < r.cfg.MinPriority || int(priority) > r.cfg.MaxPriority {
		return routing.ErrInvalidPriorityRange
	}
	if err := routing.VerifyHostname(project, r.cfg.BaseDomain, host); err != nil {
		return err
	}
	if err := r.targetARN(project, target); err != nil {
		return err
	}
	out, err := r.client.CreateRule(ctx, &elbv2.CreateRuleInput{ListenerArn: aws.String(r.cfg.ListenerARN), Priority: aws.Int32(priority),
		Conditions: []types.RuleCondition{{Field: aws.String("host-header"), HostHeaderConfig: &types.HostHeaderConditionConfig{Values: []string{host}}}},
		Actions:    []types.Action{{Type: types.ActionTypeEnumForward, TargetGroupArn: aws.String(target)}}, Tags: r.tags(project)})
	if err != nil {
		var conflict *types.PriorityInUseException
		if errors.As(err, &conflict) {
			return fmt.Errorf("%w: %w", routing.ErrPriorityInUse, err)
		}
		return fmt.Errorf("alb: create host rule (may have applied): %w", err)
	}
	if out == nil || len(out.Rules) != 1 {
		return errors.New("alb: unexpected rule creation response")
	}
	rule := out.Rules[0]
	if err := r.verifyRuleARN(aws.ToString(rule.RuleArn)); err != nil {
		return err
	}
	actualHost, err := hostValue(rule)
	if err != nil {
		return err
	}
	actualTarget, err := forwardTarget(rule)
	if err != nil {
		return err
	}
	if aws.ToBool(rule.IsDefault) || aws.ToString(rule.Priority) != strconv.FormatInt(int64(priority), 10) || len(rule.Conditions) != 1 || actualHost != host ||
		actualTarget != target {
		return errors.New("alb: created rule does not match requested routing")
	}
	tags, err := r.readTags(ctx, aws.ToString(rule.RuleArn))
	if err != nil {
		return err
	}
	if tags[namespaceKey] != r.cfg.Namespace || tags[ownerKey] != project {
		return errors.New("alb: created rule ownership mismatch")
	}
	return nil
}

var _ routing.RuleAPI = (*Router)(nil)
