// Package dynamodb provides durable release snapshots and non-expiring locks.
// Locks favor safety over availability: a crashed holder requires explicit
// operator recovery after proving no actor can still mutate the resources.
package dynamodb

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/aws/arn"
	"github.com/aws/aws-sdk-go-v2/feature/dynamodb/attributevalue"
	ddb "github.com/aws/aws-sdk-go-v2/service/dynamodb"
	"github.com/aws/aws-sdk-go-v2/service/dynamodb/types"
	"github.com/aws/aws-sdk-go-v2/service/sts"

	"Zero_Devops/worker_server/internal/awsdeployment/domain"
	"Zero_Devops/worker_server/internal/awsdeployment/routing"
)

const ownerAttribute = "owner"

const lockStateAcquiring = "acquiring"

type api interface {
	Options() ddb.Options
	DescribeTable(context.Context, *ddb.DescribeTableInput, ...func(*ddb.Options)) (*ddb.DescribeTableOutput, error)
	GetItem(context.Context, *ddb.GetItemInput, ...func(*ddb.Options)) (*ddb.GetItemOutput, error)
	TransactWriteItems(context.Context, *ddb.TransactWriteItemsInput, ...func(*ddb.Options)) (*ddb.TransactWriteItemsOutput, error)
	PutItem(context.Context, *ddb.PutItemInput, ...func(*ddb.Options)) (*ddb.PutItemOutput, error)
	DeleteItem(context.Context, *ddb.DeleteItemInput, ...func(*ddb.Options)) (*ddb.DeleteItemOutput, error)
}
type identityAPI interface {
	GetCallerIdentity(context.Context, *sts.GetCallerIdentityInput, ...func(*sts.Options)) (*sts.GetCallerIdentityOutput, error)
}

// Config defines the settings required by this adapter.
type Config struct{ AccountID, Region, Table, Namespace, EndpointURL string }

// Store uses a string pk/sk table, strongly consistent reads, atomic latest/live
// snapshot persistence and token-owned conditional locks. It never writes TTL
// attributes; time-based lock expiry is unsafe without remote-operation fencing.
type Store struct {
	client api
	cfg    Config
	mu     sync.Mutex
	held   map[string]string
}

// New verifies caller identity and the configured table metadata (read-only AWS).
func New(ctx context.Context, cfg Config, sdk aws.Config) (*Store, error) {
	endpoint := func(o *ddb.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	}
	stsEndpoint := func(o *sts.Options) {
		if cfg.EndpointURL != "" {
			o.BaseEndpoint = aws.String(cfg.EndpointURL)
		}
	}
	return newWithClients(ctx, cfg, ddb.NewFromConfig(sdk, endpoint), sts.NewFromConfig(sdk, stsEndpoint))
}
func newWithClients(ctx context.Context, cfg Config, client api, identity identityAPI) (*Store, error) {
	if client == nil || identity == nil || len(cfg.AccountID) != 12 || strings.Trim(cfg.AccountID, "0123456789") != "" || cfg.Region == "" ||
		strings.HasPrefix(cfg.Region, "cn-") || strings.HasPrefix(cfg.Region, "us-gov-") || client.Options().Region != cfg.Region || len(cfg.Table) < 3 ||
		len(cfg.Table) > 255 || strings.Trim(cfg.Table, "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_.-") != "" ||
		cfg.Namespace == "" || len(cfg.Namespace) > 40 || strings.Trim(cfg.Namespace, "abcdefghijklmnopqrstuvwxyz0123456789-") != "" {
		return nil, errors.New("dynamodb: invalid clients, account, region, table or namespace")
	}
	if err := verifyCaller(ctx, identity, cfg.AccountID); err != nil {
		return nil, err
	}
	if err := verifyTable(ctx, client, cfg); err != nil {
		return nil, err
	}
	return &Store{client: client, cfg: cfg, held: map[string]string{}}, nil
}
func verifyCaller(ctx context.Context, identity identityAPI, accountID string) error {
	out, err := identity.GetCallerIdentity(ctx, &sts.GetCallerIdentityInput{})
	if err != nil {
		return fmt.Errorf("dynamodb: verify caller: %w", err)
	}
	if out == nil || aws.ToString(out.Account) != accountID {
		return errors.New("dynamodb: caller account mismatch")
	}
	id, err := arn.Parse(aws.ToString(out.Arn))
	if err != nil || id.Partition != "aws" || id.AccountID != accountID || (id.Service != "sts" && id.Service != "iam") {
		return errors.New("dynamodb: caller ARN mismatch")
	}
	return nil
}

func verifyTable(ctx context.Context, client api, cfg Config) error {
	described, err := client.DescribeTable(ctx, &ddb.DescribeTableInput{TableName: aws.String(cfg.Table)})
	if err != nil {
		return fmt.Errorf("dynamodb: describe table: %w", err)
	}
	if described == nil || described.Table == nil {
		return errors.New("dynamodb: empty table metadata")
	}
	t := described.Table
	want := "arn:aws:dynamodb:" + cfg.Region + ":" + cfg.AccountID + ":table/" + cfg.Table
	if aws.ToString(t.TableArn) != want || aws.ToString(t.TableName) != cfg.Table || t.TableStatus != types.TableStatusActive || len(t.KeySchema) != 2 {
		return errors.New("dynamodb: table identity or schema mismatch")
	}
	keys := map[string]types.KeyType{}
	for _, k := range t.KeySchema {
		keys[aws.ToString(k.AttributeName)] = k.KeyType
	}
	if keys["pk"] != types.KeyTypeHash || keys["sk"] != types.KeyTypeRange {
		return errors.New("dynamodb: string pk/sk table required")
	}
	for _, name := range []string{"pk", "sk"} {
		found := false
		for _, a := range t.AttributeDefinitions {
			if aws.ToString(a.AttributeName) == name && a.AttributeType == types.ScalarAttributeTypeS {
				found = true
			}
		}
		if !found {
			return errors.New("dynamodb: key attributes must be strings")
		}
	}
	return nil
}

func str(v string) types.AttributeValue { return &types.AttributeValueMemberS{Value: v} }
func (s *Store) key(pk, sk string) map[string]types.AttributeValue {
	return map[string]types.AttributeValue{"pk": str(s.cfg.Namespace + "#" + pk), "sk": str(sk)}
}
func (s *Store) tableName() string { return s.cfg.Table }

// Save atomically updates the attempt/latest snapshots, and the independent
// latest-live snapshot only on success. A pending/failed same-version retry
// cannot erase the last live artifact/revision. Call under the project lock.
func (s *Store) Save(ctx context.Context, r domain.Release) error {
	if err := routing.ValidateProject(r.Project); err != nil {
		return err
	}
	if r.DeploymentID == "" || r.Generation < 1 || r.Version < 1 || (r.Type != domain.Static && r.Type != domain.Dynamic) ||
		(r.Status != domain.StatusPending && r.Status != domain.StatusFailed && r.Status != domain.StatusLive && r.Status != domain.StatusRolledback) {
		return errors.New("dynamodb: invalid release")
	}
	data, err := attributevalue.Marshal(r)
	if err != nil {
		return err
	}
	keys := []string{"attempt#" + strconv.Itoa(r.Version), "latest"}
	if r.Status == domain.StatusLive {
		keys = append(keys, "live")
	}
	s.mu.Lock()
	owner := s.held[r.Project]
	s.mu.Unlock()
	if owner == "" || owner == lockStateAcquiring {
		return errors.New("dynamodb: saving requires a locally owned project lock")
	}
	// Database fencing prevents a delayed old transaction from committing
	// after ownership changes. It does NOT fence AWS mutations or authorize TTL.
	items := make([]types.TransactWriteItem, 0, len(keys)+1)
	items = append(items, types.TransactWriteItem{ConditionCheck: &types.ConditionCheck{
		TableName: aws.String(s.tableName()), Key: s.key("lock#project#"+r.Project, "lock"),
		ConditionExpression:       aws.String("#owner = :owner"),
		ExpressionAttributeNames:  map[string]string{"#owner": ownerAttribute},
		ExpressionAttributeValues: map[string]types.AttributeValue{":owner": str(owner)},
	}})
	for _, sk := range keys {
		item := s.key("release#"+r.Project, sk)
		item["release"] = data
		items = append(items, types.TransactWriteItem{Put: &types.Put{TableName: aws.String(s.tableName()), Item: item}})
	}
	_, err = s.client.TransactWriteItems(ctx, &ddb.TransactWriteItemsInput{TransactItems: items})
	if err != nil {
		return fmt.Errorf("%w: dynamodb save transaction may have applied: %w", domain.ErrRecoveryRequired, err)
	}
	return nil
}
func (s *Store) read(ctx context.Context, project, sk string) (domain.Release, error) {
	if err := routing.ValidateProject(project); err != nil {
		return domain.Release{}, err
	}
	out, err := s.client.GetItem(ctx, &ddb.GetItemInput{TableName: aws.String(s.tableName()), Key: s.key("release#"+project, sk), ConsistentRead: aws.Bool(true)})
	if err != nil {
		return domain.Release{}, fmt.Errorf("dynamodb: read release: %w", err)
	}
	if out == nil {
		return domain.Release{}, errors.New("dynamodb: empty read response")
	}
	if len(out.Item) == 0 {
		return domain.Release{}, domain.ErrReleaseNotFound
	}
	var r domain.Release
	if out.Item["release"] == nil {
		return r, errors.New("dynamodb: missing release snapshot")
	}
	if err := attributevalue.Unmarshal(out.Item["release"], &r); err != nil {
		return r, err
	}
	if r.Project != project || r.Version < 1 || (sk == "live" && r.Status != domain.StatusLive) {
		return domain.Release{}, errors.New("dynamodb: release snapshot identity mismatch")
	}
	return r, nil
}

// LatestLive returns the current live release for the project.
func (s *Store) LatestLive(ctx context.Context, project string) (domain.Release, error) {
	return s.read(ctx, project, "live")
}

// GetLatest returns the latest recorded release for the project.
func (s *Store) GetLatest(ctx context.Context, project string) (domain.Release, error) {
	return s.read(ctx, project, "latest")
}

// GetAttempt loads the release recorded for the requested build.
func (s *Store) GetAttempt(ctx context.Context, project string, version int) (domain.Release, error) {
	if version < 1 {
		return domain.Release{}, domain.ErrInvalidVersion
	}
	return s.read(ctx, project, "attempt#"+strconv.Itoa(version))
}
func token() (string, error) {
	var random [16]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(random[:]), nil
}
func (s *Store) acquire(ctx context.Context, resource string) (string, error) {
	owner, err := token()
	if err != nil {
		return "", err
	}
	item := s.key("lock#"+resource, "lock")
	item[ownerAttribute] = str(owner)
	_, err = s.client.PutItem(ctx, &ddb.PutItemInput{TableName: aws.String(s.tableName()), Item: item,
		ConditionExpression: aws.String("attribute_not_exists(pk)")})
	if err != nil {
		var conflict *types.ConditionalCheckFailedException
		if errors.As(err, &conflict) {
			return "", fmt.Errorf("%w: %s", domain.ErrLocked, resource)
		}
		// A timed-out put may have acquired the lock. Do not attempt deletion or
		// another acquisition; the uncertain item is deliberately fail-closed.
		return "", fmt.Errorf("dynamodb: acquire lock (may have applied; operator recovery required): %w", err)
	}
	return owner, nil
}
func (s *Store) release(ctx context.Context, resource, owner string) error {
	_, err := s.client.DeleteItem(ctx, &ddb.DeleteItemInput{TableName: aws.String(s.tableName()), Key: s.key("lock#"+resource, "lock"),
		ConditionExpression: aws.String("#owner = :owner"), ExpressionAttributeNames: map[string]string{"#owner": ownerAttribute},
		ExpressionAttributeValues: map[string]types.AttributeValue{":owner": str(owner)}})
	if err != nil {
		return fmt.Errorf("dynamodb: release owned lock: %w", err)
	}
	return nil
}

// Lock acquires the project deployment lock.
func (s *Store) Lock(ctx context.Context, project string) error {
	if err := routing.ValidateProject(project); err != nil {
		return err
	}
	// Reserve only this project locally; unrelated projects must not wait for
	// its network call. Failed or uncertain acquisition never grants ownership.
	s.mu.Lock()
	if s.held[project] != "" {
		s.mu.Unlock()
		return domain.ErrLocked
	}
	s.held[project] = lockStateAcquiring
	s.mu.Unlock()
	owner, err := s.acquire(ctx, "project#"+project)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		delete(s.held, project)
		return err
	}
	s.held[project] = owner
	return nil
}

// Unlock releases the project deployment lock.
func (s *Store) Unlock(ctx context.Context, project string) error {
	if err := routing.ValidateProject(project); err != nil {
		return err
	}
	s.mu.Lock()
	owner := s.held[project]
	s.mu.Unlock()
	if owner == "" || owner == lockStateAcquiring {
		return errors.New("dynamodb: no locally owned project lock")
	}
	if err := s.release(ctx, "project#"+project, owner); err != nil {
		return err
	}
	s.mu.Lock()
	if s.held[project] == owner {
		delete(s.held, project)
	}
	s.mu.Unlock()
	return nil
}

// ListenerLocks adapts the same non-expiring conditional lock to routing. Its
// release function is token-owned, does not depend on the canceled deploy
// context and has an internal timeout supplied by the caller.
type ListenerLocks struct {
	Store          *Store
	ReleaseTimeout time.Duration
}

// Lock acquires the lock for the shared listener.
func (l *ListenerLocks) Lock(ctx context.Context, listener string) (func() error, error) {
	if l == nil || l.Store == nil || l.ReleaseTimeout <= 0 {
		return nil, errors.New("dynamodb: listener locks not configured")
	}
	id, err := arn.Parse(listener)
	if err != nil || id.Partition != "aws" || id.Service != "elasticloadbalancing" || id.AccountID != l.Store.cfg.AccountID ||
		id.Region != l.Store.cfg.Region || !strings.HasPrefix(id.Resource, "listener/app/") {
		return nil, errors.New("dynamodb: invalid listener lock identity")
	}
	owner, err := l.Store.acquire(ctx, "listener#"+listener)
	if err != nil {
		return nil, err
	}
	return func() error {
		releaseCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), l.ReleaseTimeout)
		defer cancel()
		return l.Store.release(releaseCtx, "listener#"+listener, owner)
	}, nil
}

var _ domain.ReleaseStore = (*Store)(nil)
var _ domain.Locker = (*Store)(nil)
var _ routing.HostLock = (*ListenerLocks)(nil)
