package ecs

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	awsecs "github.com/aws/aws-sdk-go-v2/service/ecs"
	"github.com/aws/aws-sdk-go-v2/service/ecs/types"
)

func TestUnusableRollbackTargetPreventsReplacement(t *testing.T) {
	for _, mutate := range []func(*awsecs.DescribeTaskDefinitionOutput){
		func(o *awsecs.DescribeTaskDefinitionOutput) {
			o.TaskDefinition.Status = types.TaskDefinitionStatusInactive
		},
		func(o *awsecs.DescribeTaskDefinitionOutput) { o.Tags = nil },
		func(o *awsecs.DescribeTaskDefinitionOutput) { o.TaskDefinition.TaskDefinitionArn = aws.String(newARN) },
	} {
		f := &fakeECS{}
		r := runner(t, f, &fakeRoutes{})
		f.service = service(r, oldARN)
		f.task = func(*awsecs.DescribeTaskDefinitionInput) (*awsecs.DescribeTaskDefinitionOutput, error) {
			out := &awsecs.DescribeTaskDefinitionOutput{TaskDefinition: taskResponse(r, oldARN, 41), Tags: r.tags(project)}
			mutate(out)
			return out, nil
		}
		if _, err := r.CurrentRevision(context.Background(), project); err == nil {
			t.Fatal("unusable task accepted as rollback target")
		}
		if _, err := r.Deploy(context.Background(), project, image, 42); err == nil {
			t.Fatal("replaced service without usable rollback")
		}
		if slices.Contains(f.calls, "register") || slices.Contains(f.calls, "update") {
			t.Fatal("mutated before preflight")
		}
	}
}
func TestNamesAndRollbackTimeoutRejectedBeforeIdentity(t *testing.T) {
	for _, mutate := range []func(*Config){
		func(c *Config) { c.ContainerName = "app.v1" }, func(c *Config) { c.Namespace = "sandbox.v1" },
		func(c *Config) { c.Namespace = "1-sandbox" }, func(c *Config) { c.Namespace = "sandbox--v1" },
		func(c *Config) { c.StabilityTimeout = 16 * time.Minute },
	} {
		cfg := config()
		mutate(&cfg)
		identity := &fakeIdentity{}
		if _, err := newWithClients(context.Background(), cfg, &fakeECS{region: region}, identity, &fakeRoutes{}); err == nil {
			t.Fatal("accepted invalid configuration")
		}
		if identity.calls != 0 {
			t.Fatal("invalid config reached SDK identity call")
		}
	}
}
