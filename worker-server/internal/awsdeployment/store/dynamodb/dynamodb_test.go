package dynamodb

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"

	"github.com/aws/aws-sdk-go-v2/aws"
	ddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"
)

func config() Config {
	return Config{AccountID: "123456789012", Region: "us-east-1", Table: "sandbox-deployer", Namespace: "sandbox"}
}

type fakeIdentity struct{ account string }

func (f *fakeIdentity) GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error) {
	account := f.account
	if account == "" {
		account = "123456789012"
	}
	return &sts.GetCallerIdentityOutput{Account: aws.String(account), Arn: aws.String("arn:aws:sts::" + account + ":assumed-role/deployer/session")}, nil
}

type fakeDDB struct {
	mu             sync.Mutex
	items          map[string]map[string]types.AttributeValue
	calls          []string
	deleteErr      error
	putErr         error
	transactionErr error
	delayed        *ddb.TransactWriteItemsInput
}

func (f *fakeDDB) Options() ddb.Options { return ddb.Options{Region: "us-east-1"} }
func (f *fakeDDB) DescribeTable(context.Context, *ddb.DescribeTableInput, ...func(*ddb.Options)) (*ddb.DescribeTableOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "describe")
	return &ddb.DescribeTableOutput{Table: &types.TableDescription{TableName: aws.String("sandbox-deployer"), TableArn: aws.String("arn:aws:dynamodb:us-east-1:123456789012:table/sandbox-deployer"), TableStatus: types.TableStatusActive, KeySchema: []types.KeySchemaElement{{AttributeName: aws.String("pk"), KeyType: types.KeyTypeHash}, {AttributeName: aws.String("sk"), KeyType: types.KeyTypeRange}}, AttributeDefinitions: []types.AttributeDefinition{{AttributeName: aws.String("pk"), AttributeType: types.ScalarAttributeTypeS}, {AttributeName: aws.String("sk"), AttributeType: types.ScalarAttributeTypeS}}}}, nil
}
func itemKey(item map[string]types.AttributeValue) string {
	return item["pk"].(*types.AttributeValueMemberS).Value + "/" + item["sk"].(*types.AttributeValueMemberS).Value
}
func (f *fakeDDB) GetItem(_ context.Context, in *ddb.GetItemInput, _ ...func(*ddb.Options)) (*ddb.GetItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "get")
	if !aws.ToBool(in.ConsistentRead) || aws.ToString(in.TableName) != "sandbox-deployer" {
		return nil, errors.New("unsafe read")
	}
	return &ddb.GetItemOutput{Item: f.items[itemKey(in.Key)]}, nil
}
func (f *fakeDDB) TransactWriteItems(_ context.Context, in *ddb.TransactWriteItemsInput, _ ...func(*ddb.Options)) (*ddb.TransactWriteItemsOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "transaction")
	if f.transactionErr != nil {
		f.delayed = in
		return nil, f.transactionErr
	}
	return f.applyTransaction(in)
}

// applyTransaction validates every condition before applying any write.
// Caller holds f.mu, modeling DynamoDB's serializable atomic transaction.
func (f *fakeDDB) applyTransaction(in *ddb.TransactWriteItemsInput) (*ddb.TransactWriteItemsOutput, error) {
	if len(in.TransactItems) < 3 || in.TransactItems[0].ConditionCheck == nil {
		return nil, errors.New("missing owner fence")
	}
	c := in.TransactItems[0].ConditionCheck
	if aws.ToString(c.ConditionExpression) != "#owner = :owner" || c.ExpressionAttributeNames["#owner"] != "owner" {
		return nil, errors.New("unsafe owner fence")
	}
	lock := f.items[itemKey(c.Key)]
	if lock == nil || lock["owner"].(*types.AttributeValueMemberS).Value != c.ExpressionAttributeValues[":owner"].(*types.AttributeValueMemberS).Value {
		return nil, &types.TransactionCanceledException{}
	}
	for _, item := range in.TransactItems[1:] {
		if item.Put == nil || aws.ToString(item.Put.TableName) != "sandbox-deployer" {
			return nil, errors.New("unsafe transaction")
		}
	}
	for _, item := range in.TransactItems[1:] {
		f.items[itemKey(item.Put.Item)] = item.Put.Item
	}
	return &ddb.TransactWriteItemsOutput{}, nil
}
func (f *fakeDDB) PutItem(_ context.Context, in *ddb.PutItemInput, _ ...func(*ddb.Options)) (*ddb.PutItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "put")
	if f.putErr != nil {
		return nil, f.putErr
	}
	if aws.ToString(in.ConditionExpression) != "attribute_not_exists(pk)" || in.Item["ttl"] != nil || in.Item["expires"] != nil {
		return nil, errors.New("unsafe conditional lock")
	}
	key := itemKey(in.Item)
	if f.items[key] != nil {
		return nil, &types.ConditionalCheckFailedException{}
	}
	f.items[key] = in.Item
	return &ddb.PutItemOutput{}, nil
}
func (f *fakeDDB) DeleteItem(_ context.Context, in *ddb.DeleteItemInput, _ ...func(*ddb.Options)) (*ddb.DeleteItemOutput, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, "delete")
	if f.deleteErr != nil {
		return nil, f.deleteErr
	}
	if aws.ToString(in.ConditionExpression) != "#owner = :owner" {
		return nil, errors.New("unconditional unlock")
	}
	item := f.items[itemKey(in.Key)]
	if item == nil || item["owner"].(*types.AttributeValueMemberS).Value != in.ExpressionAttributeValues[":owner"].(*types.AttributeValueMemberS).Value {
		return nil, &types.ConditionalCheckFailedException{}
	}
	delete(f.items, itemKey(in.Key))
	return &ddb.DeleteItemOutput{}, nil
}
func storage(t *testing.T, f *fakeDDB) *Store {
	t.Helper()
	if f.items == nil {
		f.items = map[string]map[string]types.AttributeValue{}
	}
	s, err := newWithClients(context.Background(), config(), f, &fakeIdentity{})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func TestDurableLatestLiveSurvivesSameVersionRetry(t *testing.T) {
	f := &fakeDDB{}
	s := storage(t, f)
	ctx := context.Background()
	if err := s.Lock(ctx, "my-app"); err != nil {
		t.Fatal(err)
	}
	live := domain.Release{DeploymentID: "dep-01", Generation: 1, Project: "my-app", Version: 1, Type: domain.Static, ArtifactKey: "artifacts/my-app/1.tar", Status: domain.StatusLive}
	if err := s.Save(ctx, live); err != nil {
		t.Fatal(err)
	}
	pending := live
	pending.Status = domain.StatusPending
	pending.ArtifactKey = "artifacts/my-app/retry.tar"
	if err := s.Save(ctx, pending); err != nil {
		t.Fatal(err)
	}
	// New store instance proves snapshots aren't local memory state.
	other := storage(t, f)
	if got, err := other.LatestLive(ctx, "my-app"); err != nil || got != live {
		t.Fatalf("live %+v %v", got, err)
	}
	if got, err := other.GetLatest(ctx, "my-app"); err != nil || got != pending {
		t.Fatalf("latest %+v %v", got, err)
	}
	if got, err := other.GetAttempt(ctx, "my-app", 1); err != nil || got != pending {
		t.Fatalf("attempt %+v %v", got, err)
	}
	if _, err := other.GetLatest(ctx, "other-app"); !errors.Is(err, domain.ErrReleaseNotFound) {
		t.Fatalf("missing %v", err)
	}
}
func TestTwoProcessesCannotOwnSameProject(t *testing.T) {
	f := &fakeDDB{}
	a := storage(t, f)
	b := storage(t, f)
	ctx := context.Background()
	if err := a.Lock(ctx, "my-app"); err != nil {
		t.Fatal(err)
	}
	if err := b.Lock(ctx, "my-app"); !errors.Is(err, domain.ErrLocked) {
		t.Fatalf("second holder %v", err)
	}
	if err := b.Unlock(ctx, "my-app"); err == nil {
		t.Fatal("non-owner unlocked project")
	}
	if err := a.Unlock(ctx, "my-app"); err != nil {
		t.Fatal(err)
	}
	if err := b.Lock(ctx, "my-app"); err != nil {
		t.Fatal(err)
	}
	if err := b.Unlock(ctx, "my-app"); err != nil {
		t.Fatal(err)
	}
}
func TestFailedUnlockRetainsTokenForRetry(t *testing.T) {
	f := &fakeDDB{}
	s := storage(t, f)
	ctx := context.Background()
	if err := s.Lock(ctx, "my-app"); err != nil {
		t.Fatal(err)
	}
	f.deleteErr = errors.New("network failure")
	if err := s.Unlock(ctx, "my-app"); err == nil || s.held["my-app"] == "" {
		t.Fatal("lost lock token after failed release")
	}
	f.deleteErr = nil
	if err := s.Unlock(ctx, "my-app"); err != nil {
		t.Fatal(err)
	}
}
func TestStaleListenerUnlockCannotDeleteNewOwner(t *testing.T) {
	f := &fakeDDB{}
	s := storage(t, f)
	locks := &ListenerLocks{Store: s, ReleaseTimeout: time.Second}
	listener := "arn:aws:elasticloadbalancing:us-east-1:123456789012:listener/app/test/111/222"
	release1, err := locks.Lock(context.Background(), listener)
	if err != nil {
		t.Fatal(err)
	}
	if err := release1(); err != nil {
		t.Fatal(err)
	}
	release2, err := locks.Lock(context.Background(), listener)
	if err != nil {
		t.Fatal(err)
	}
	if err := release1(); err == nil {
		t.Fatal("stale owner deleted replacement lock")
	}
	if err := release2(); err != nil {
		t.Fatal(err)
	}
}
func TestConcurrentLockSingleWinner(t *testing.T) {
	f := &fakeDDB{}
	var stores []*Store
	for range 10 {
		stores = append(stores, storage(t, f))
	}
	var wg sync.WaitGroup
	wins := make(chan *Store, 10)
	for _, s := range stores {
		wg.Go(func() {
			if err := s.Lock(context.Background(), "my-app"); err == nil {
				wins <- s
			} else if !errors.Is(err, domain.ErrLocked) {
				t.Errorf("lock %v", err)
			}
		})
	}
	wg.Wait()
	close(wins)
	count := 0
	for winner := range wins {
		count++
		if err := winner.Unlock(context.Background(), "my-app"); err != nil {
			t.Fatal(err)
		}
	}
	if count != 1 {
		t.Fatalf("%d lock winners", count)
	}
}
func TestIdentityAndUncertainLockFailClosed(t *testing.T) {
	f := &fakeDDB{items: map[string]map[string]types.AttributeValue{}}
	if _, err := newWithClients(context.Background(), config(), f, &fakeIdentity{account: "999999999999"}); err == nil || len(f.calls) != 0 {
		t.Fatal("wrong identity accessed DDB")
	}
	s := storage(t, f)
	f.putErr = context.DeadlineExceeded
	if err := s.Lock(context.Background(), "my-app"); !errors.Is(err, context.DeadlineExceeded) || len(s.held) != 0 {
		t.Fatalf("uncertain lock %v held=%v", err, s.held)
	}
	if err := s.Unlock(context.Background(), "my-app"); err == nil {
		t.Fatal("uncertain acquire allowed unlock without token")
	}
}
