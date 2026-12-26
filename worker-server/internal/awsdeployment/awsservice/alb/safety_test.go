package alb

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"Zero_Devops/worker_server/internal/awsdeployment/routing"

	"github.com/aws/aws-sdk-go-v2/aws"
	elbv2 "github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2"
	"github.com/aws/aws-sdk-go-v2/service/elasticloadbalancingv2/types"
)

func TestEarlierPathRulePreventsCreationAndReuse(t *testing.T) {
	for _, reuse := range []bool{false, true} {
		f := &fakeALB{}
		r := router(t, f, &fakeLock{})
		ownedTags(r, f)
		existingTarget(f)
		f.tags = func(in *elbv2.DescribeTagsInput) (*elbv2.DescribeTagsOutput, error) {
			tags := r.tags(project)
			if strings.HasSuffix(in.ResourceArns[0], "foreign") {
				tags = nil
			}
			return &elbv2.DescribeTagsOutput{TagDescriptions: []types.TagDescription{{ResourceArn: aws.String(in.ResourceArns[0]), Tags: tags}}}, nil
		}
		f.rules = func(*elbv2.DescribeRulesInput) (*elbv2.DescribeRulesOutput, error) {
			rules := []types.Rule{defaultRule(), {RuleArn: aws.String(ruleBase + "foreign"), Priority: aws.String("1"), Conditions: []types.RuleCondition{{Field: aws.String("path-pattern"), Values: []string{"/admin/*"}}}}}
			if reuse {
				rules = append(rules, goodRule(100))
			}
			return &elbv2.DescribeRulesOutput{Rules: rules}, nil
		}
		if _, err := r.Ensure(context.Background(), project); !errors.Is(err, routing.ErrHostConflict) {
			t.Fatalf("shadowed rule allowed: %v", err)
		}
		if slices.Contains(f.calls, "createRule") {
			t.Fatal("created shadowed rule")
		}
	}
}
func TestInvalidALBHostFailsBeforeTargetCreation(t *testing.T) {
	for _, base := range []string{strings.Repeat("a", 63) + "." + strings.Repeat("b", 63) + ".com", "apps.example.123"} {
		f := &fakeALB{}
		r := router(t, f, &fakeLock{})
		r.cfg.BaseDomain = base
		f.calls = nil
		if _, err := r.Ensure(context.Background(), project); err == nil {
			t.Fatal("invalid ALB host accepted")
		}
		if len(f.calls) != 0 {
			t.Fatalf("invalid host made AWS call %v", f.calls)
		}
	}
}
