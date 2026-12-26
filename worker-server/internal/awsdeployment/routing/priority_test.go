package routing

import (
	"context"
	"errors"
	"sync"
	"testing"
)

const testTargetGroup = "tg-prod-my-app-0123456789abcdef"

type fakeRuleAPI struct {
	mu          sync.Mutex
	rules       []Rule
	createCalls int
	failCreates int // fail the next N creates with ErrPriorityInUse

	listCalls int
	gateAfter int
	gate      chan struct{}
	gateOnce  sync.Once
}

func (f *fakeRuleAPI) ListRules(context.Context) ([]Rule, error) {
	f.mu.Lock()
	rules := append([]Rule(nil), f.rules...)
	n := f.listCalls
	f.listCalls++
	gate, after := f.gate, f.gateAfter
	if gate != nil && f.listCalls >= after {
		f.gateOnce.Do(func() { close(gate) })
	}
	f.mu.Unlock()
	// Hold the first `after` listers until all of them have observed the same
	// pre-create view, reproducing a real cross-process allocation race.
	if gate != nil && n < after {
		<-gate
	}
	return rules, nil
}

// CreateRule deliberately models real ALB: a duplicate host condition at a
// different priority is allowed. Only a duplicate priority is rejected. This is
// why priority conflict retry alone cannot guarantee one host rule per project.
func (f *fakeRuleAPI) CreateRule(_ context.Context, priority int, host, project, targetGroup string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.createCalls++
	if f.failCreates > 0 {
		f.failCreates--
		return ErrPriorityInUse
	}
	for _, rule := range f.rules {
		if rule.Priority == priority {
			return ErrPriorityInUse
		}
	}
	f.rules = append(f.rules, Rule{Priority: priority, Host: host, Project: project, TargetGroup: targetGroup})
	return nil
}

// fakeHostLock is a deterministic in-memory test double. It serializes the same
// listener/host across goroutines, but it provides no cross-machine safety and
// must never be used as an AWS adapter.
type fakeHostLock struct {
	mu       sync.Mutex
	locks    map[string]*sync.Mutex
	acq      map[string]int
	releases int
	err      error
}

func newFakeHostLock() *fakeHostLock {
	return &fakeHostLock{locks: map[string]*sync.Mutex{}, acq: map[string]int{}}
}

func (l *fakeHostLock) Lock(_ context.Context, listener string) (func() error, error) {
	if l.err != nil {
		return nil, l.err
	}
	key := listener
	l.mu.Lock()
	m := l.locks[key]
	if m == nil {
		m = &sync.Mutex{}
		l.locks[key] = m
	}
	l.mu.Unlock()

	m.Lock()
	l.mu.Lock()
	l.acq[key]++
	l.mu.Unlock()

	var once sync.Once
	return func() error {
		once.Do(func() {
			m.Unlock()
			l.mu.Lock()
			l.releases++
			l.mu.Unlock()
		})
		return nil
	}, nil
}

func (l *fakeHostLock) acquisitions(listener, _ string) int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.acq[listener]
}

func newTestAllocator(t *testing.T, api RuleAPI, minPriority, maxPriority, attempts int) *PriorityAllocator {
	t.Helper()
	return newTestAllocatorWithLock(t, api, newFakeHostLock(), minPriority, maxPriority, attempts)
}

func newTestAllocatorWithLock(t *testing.T, api RuleAPI, lock HostLock, minPriority, maxPriority, attempts int) *PriorityAllocator {
	t.Helper()
	a, err := NewPriorityAllocator(api, "listener-1", lock, minPriority, maxPriority, attempts)
	if err != nil {
		t.Fatal(err)
	}
	return a
}

func TestEnsureRuleAllocatesLowestFreeAndIsIdempotent(t *testing.T) {
	api := &fakeRuleAPI{rules: []Rule{
		{Priority: 11, Host: "", Project: ""}, // non-host rule still consumes a priority
		{Priority: 12, Host: "other.example.com", Project: "other", TargetGroup: "tg-other"},
	}}
	a := newTestAllocator(t, api, 10, 20, 5)

	priority, err := a.EnsureRule(context.Background(), "my-app", "my-app.example.com", testTargetGroup)
	if err != nil {
		t.Fatal(err)
	}
	if priority != 10 {
		t.Fatalf("priority = %d, want lowest free 10", priority)
	}
	if len(api.rules) != 3 || api.createCalls != 1 {
		t.Fatalf("rules = %+v, creates = %d", api.rules, api.createCalls)
	}
	if got := api.rules[2].TargetGroup; got != testTargetGroup {
		t.Fatalf("created rule target group = %q, want %q", got, testTargetGroup)
	}

	again, err := a.EnsureRule(context.Background(), "my-app", "my-app.example.com", testTargetGroup)
	if err != nil {
		t.Fatal(err)
	}
	if again != priority {
		t.Fatalf("idempotent priority = %d, want %d", again, priority)
	}
	if api.createCalls != 1 {
		t.Fatalf("idempotent call created another rule: %d", api.createCalls)
	}
}

func TestEnsureRuleRetriesActualPriorityConflictUnderOneLock(t *testing.T) {
	api := &fakeRuleAPI{failCreates: 2}
	lock := newFakeHostLock()
	a := newTestAllocatorWithLock(t, api, lock, 100, 102, 5)

	priority, err := a.EnsureRule(context.Background(), "my-app", "my-app.example.com", testTargetGroup)
	if err != nil {
		t.Fatal(err)
	}
	if priority != 100 {
		t.Fatalf("priority = %d, want 100 after retries", priority)
	}
	if api.createCalls != 3 {
		t.Fatalf("create calls = %d, want 3", api.createCalls)
	}
	// The lease must cover the complete list/create/retry critical section,
	// not be reacquired per attempt.
	if got := lock.acquisitions("listener-1", ""); got != 1 {
		t.Fatalf("lock acquisitions = %d, want 1 for the whole retry sequence", got)
	}
	if lock.releases != 1 {
		t.Fatalf("lock releases = %d, want 1", lock.releases)
	}
}

func TestEnsureRuleRetriesExhausted(t *testing.T) {
	api := &fakeRuleAPI{failCreates: 10}
	a := newTestAllocator(t, api, 100, 102, 2)

	_, err := a.EnsureRule(context.Background(), "my-app", "my-app.example.com", testTargetGroup)
	if !errors.Is(err, ErrPriorityInUse) {
		t.Fatalf("error = %v, want ErrPriorityInUse", err)
	}
	if api.createCalls != 2 {
		t.Fatalf("create calls = %d, want bounded 2", api.createCalls)
	}
}

func TestEnsureRuleFailsClosedOnForeignOwner(t *testing.T) {
	host := "my-app.example.com"
	api := &fakeRuleAPI{rules: []Rule{{Priority: 10, Host: host, Project: "other-app", TargetGroup: testTargetGroup}}}
	a := newTestAllocator(t, api, 10, 20, 3)

	_, err := a.EnsureRule(context.Background(), "my-app", host, testTargetGroup)
	if !errors.Is(err, ErrHostConflict) {
		t.Fatalf("error = %v, want ErrHostConflict", err)
	}
	if api.createCalls != 0 {
		t.Fatalf("foreign rule was mutated: creates = %d", api.createCalls)
	}
}

func TestEnsureRuleFailsClosedOnTargetGroupMismatch(t *testing.T) {
	host := "my-app.example.com"
	for _, tc := range []struct {
		name        string
		targetGroup string
	}{
		{name: "different target group", targetGroup: "tg-prod-other-app-0123456789abcdef"},
		{name: "missing target group tag", targetGroup: ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := &fakeRuleAPI{rules: []Rule{{
				Priority: 10, Host: host, Project: "my-app", TargetGroup: tc.targetGroup,
			}}}
			a := newTestAllocator(t, api, 10, 20, 3)

			_, err := a.EnsureRule(context.Background(), "my-app", host, testTargetGroup)
			if !errors.Is(err, ErrHostConflict) {
				t.Fatalf("error = %v, want ErrHostConflict", err)
			}
			if api.createCalls != 0 {
				t.Fatalf("mismatched rule was mutated: creates = %d", api.createCalls)
			}
		})
	}
}

func TestEnsureRuleFailsClosedWhenProjectOwnsAnotherHost(t *testing.T) {
	api := &fakeRuleAPI{rules: []Rule{{Priority: 10, Host: "old.example.com", Project: "my-app", TargetGroup: testTargetGroup}}}
	a := newTestAllocator(t, api, 10, 20, 3)

	_, err := a.EnsureRule(context.Background(), "my-app", "my-app.example.com", testTargetGroup)
	if !errors.Is(err, ErrHostConflict) {
		t.Fatalf("error = %v, want ErrHostConflict", err)
	}
	if api.createCalls != 0 {
		t.Fatalf("existing owned rule was mutated: creates = %d", api.createCalls)
	}
}

func TestEnsureRuleNoFreePriority(t *testing.T) {
	api := &fakeRuleAPI{rules: []Rule{
		{Priority: 10, Host: "a.example.com", Project: "a", TargetGroup: "tg-a"},
		{Priority: 11, Host: "b.example.com", Project: "b", TargetGroup: "tg-b"},
	}}
	a := newTestAllocator(t, api, 10, 11, 3)

	_, err := a.EnsureRule(context.Background(), "my-app", "my-app.example.com", testTargetGroup)
	if !errors.Is(err, ErrNoFreePriority) {
		t.Fatalf("error = %v, want ErrNoFreePriority", err)
	}
}

func TestEnsureRuleRejectsIncompleteRuleList(t *testing.T) {
	api := &fakeRuleAPI{rules: []Rule{
		{Priority: 10, Host: "a.example.com", Project: "a", TargetGroup: "tg-a"},
		{Priority: 10, Host: "b.example.com", Project: "b", TargetGroup: "tg-b"},
	}}
	a := newTestAllocator(t, api, 10, 20, 3)

	_, err := a.EnsureRule(context.Background(), "my-app", "my-app.example.com", testTargetGroup)
	if !errors.Is(err, ErrIncompleteRules) {
		t.Fatalf("duplicate priority error = %v, want ErrIncompleteRules", err)
	}
}

// Real ALB allows duplicate host conditions at distinct priorities. Without
// external coordination both creates succeed, so priority conflict handling
// alone cannot preserve the one-rule-per-host invariant.
func TestFakeRuleAPIAllowsDuplicateHostAtDifferentPriorities(t *testing.T) {
	api := &fakeRuleAPI{}
	ctx := context.Background()
	const host = "my-app.example.com"
	if err := api.CreateRule(ctx, 10, host, "my-app", testTargetGroup); err != nil {
		t.Fatal(err)
	}
	if err := api.CreateRule(ctx, 11, host, "my-app", testTargetGroup); err != nil {
		t.Fatalf("ALB-realistic duplicate host create rejected: %v", err)
	}
	if len(api.rules) != 2 {
		t.Fatalf("rules = %+v, want two same-host rules", api.rules)
	}
}

func TestEnsureRuleRejectsPreExistingDuplicateHost(t *testing.T) {
	const host = "my-app.example.com"
	api := &fakeRuleAPI{rules: []Rule{
		{Priority: 10, Host: host, Project: "my-app", TargetGroup: testTargetGroup},
		{Priority: 11, Host: host, Project: "my-app", TargetGroup: testTargetGroup},
	}}
	a := newTestAllocator(t, api, 10, 20, 3)

	_, err := a.EnsureRule(context.Background(), "my-app", host, testTargetGroup)
	if !errors.Is(err, ErrHostConflict) {
		t.Fatalf("duplicate host error = %v, want ErrHostConflict", err)
	}
	if api.createCalls != 0 {
		t.Fatalf("duplicate host was mutated: creates = %d", api.createCalls)
	}
}

func TestEnsureRuleFailsClosedWhenLockUnavailable(t *testing.T) {
	api := &fakeRuleAPI{}
	lock := newFakeHostLock()
	lock.err = errors.New("lease unavailable")
	a := newTestAllocatorWithLock(t, api, lock, 10, 20, 3)

	_, err := a.EnsureRule(context.Background(), "my-app", "my-app.example.com", testTargetGroup)
	if !errors.Is(err, ErrHostLock) {
		t.Fatalf("error = %v, want ErrHostLock", err)
	}
	if api.listCalls != 0 || api.createCalls != 0 {
		t.Fatalf("lock failure touched the rule API: lists = %d creates = %d", api.listCalls, api.createCalls)
	}
}

func TestEnsureRuleValidatesInputs(t *testing.T) {
	api := &fakeRuleAPI{}
	a := newTestAllocator(t, api, 10, 20, 3)
	if _, err := a.EnsureRule(context.Background(), "Bad", "bad.example.com", testTargetGroup); !errors.Is(err, ErrInvalidProject) {
		t.Fatalf("bad project error = %v", err)
	}
	if _, err := a.EnsureRule(context.Background(), "my-app", "localhost", testTargetGroup); !errors.Is(err, ErrInvalidHostname) {
		t.Fatalf("bad host error = %v", err)
	}
	for _, targetGroup := range []string{""} {
		if _, err := a.EnsureRule(context.Background(), "my-app", "my-app.example.com", targetGroup); !errors.Is(err, ErrInvalidTargetGroup) {
			t.Errorf("target group %q error = %v, want ErrInvalidTargetGroup", targetGroup, err)
		}
	}
	arn := "arn:aws:elasticloadbalancing:us-east-1:123456789012:targetgroup/my-app/0123456789abcdef"
	if _, err := a.EnsureRule(context.Background(), "my-app", "my-app.example.com", arn); err != nil {
		t.Fatalf("actual target group ARN rejected as identity: %v", err)
	}
	for _, tc := range []struct{ min, max, attempts int }{
		{0, 10, 1}, {10, 50001, 1}, {20, 10, 1}, {10, 20, 0},
	} {
		if _, err := NewPriorityAllocator(api, "listener-1", newFakeHostLock(), tc.min, tc.max, tc.attempts); !errors.Is(err, ErrInvalidPriorityRange) {
			t.Errorf("range %+v error = %v, want ErrInvalidPriorityRange", tc, err)
		}
	}
	if _, err := NewPriorityAllocator(nil, "listener-1", newFakeHostLock(), 10, 20, 1); !errors.Is(err, ErrInvalidPriorityRange) {
		t.Errorf("nil API error = %v", err)
	}
	if _, err := NewPriorityAllocator(api, "", newFakeHostLock(), 10, 20, 1); !errors.Is(err, ErrInvalidListener) {
		t.Errorf("empty listener error = %v, want ErrInvalidListener", err)
	}
	if _, err := NewPriorityAllocator(api, "listener-1", nil, 10, 20, 1); !errors.Is(err, ErrHostLock) {
		t.Errorf("nil lock error = %v, want ErrHostLock", err)
	}
}

func TestEnsureRuleFailsClosedForBypassedInvalidAllocator(t *testing.T) {
	for _, allocator := range []*PriorityAllocator{nil, {}, {Listener: "listener", API: &fakeRuleAPI{}, Min: 1, Max: 20, MaxAttempts: 2}} {
		if _, err := allocator.EnsureRule(context.Background(), "my-app", "my-app.example.com", testTargetGroup); err == nil {
			t.Fatalf("invalid allocator %+v unexpectedly succeeded", allocator)
		}
	}
}

// Two allocators observe the same empty listener, both choose the lowest
// priority, and only the CreateRule conflict retry keeps them distinct. No
// in-memory lock is involved for different hosts.
func TestEnsureRuleConcurrentAllocationConverges(t *testing.T) {
	api := &fakeRuleAPI{}
	lock := newFakeHostLock()
	a := newTestAllocatorWithLock(t, api, lock, 1, 2, 10)

	type result struct {
		project  string
		priority int
		err      error
	}
	results := make(chan result, 2)
	var start sync.WaitGroup
	start.Add(2)
	for _, project := range []string{"app-a", "app-b"} {
		go func(project string) {
			start.Done()
			start.Wait()
			priority, err := a.EnsureRule(context.Background(), project, project+".example.com", "tg-"+project)
			results <- result{project: project, priority: priority, err: err}
		}(project)
	}

	seen := map[int]string{}
	for i := 0; i < 2; i++ {
		got := <-results
		if got.err != nil {
			t.Fatalf("%s: %v", got.project, got.err)
		}
		if other, duplicate := seen[got.priority]; duplicate {
			t.Fatalf("priority %d assigned to both %s and %s", got.priority, other, got.project)
		}
		seen[got.priority] = got.project
	}
	if len(seen) != 2 {
		t.Fatalf("priorities = %v, want two distinct values", seen)
	}
	if len(api.rules) != 2 {
		t.Fatalf("rules = %+v, want 2", api.rules)
	}
}

// The injected shared lock serializes the same listener/host from the complete
// listing through creation, so a same-host race converges on one rule. This is
// a deterministic fake; AWS needs a distributed lease with the same scope.
func TestEnsureRuleConcurrentSameHostCreatesSingleRule(t *testing.T) {
	api := &fakeRuleAPI{}
	lock := newFakeHostLock()
	const host = "my-app.example.com"

	type result struct {
		priority int
		err      error
	}
	results := make(chan result, 2)
	var start sync.WaitGroup
	start.Add(2)
	for i := 0; i < 2; i++ {
		a := newTestAllocatorWithLock(t, api, lock, 10, 20, 5)
		go func() {
			start.Done()
			start.Wait()
			priority, err := a.EnsureRule(context.Background(), "my-app", host, testTargetGroup)
			results <- result{priority: priority, err: err}
		}()
	}

	priorities := map[int]bool{}
	for i := 0; i < 2; i++ {
		got := <-results
		if got.err != nil {
			t.Fatalf("same-host allocation: %v", got.err)
		}
		priorities[got.priority] = true
	}
	if len(priorities) != 1 {
		t.Fatalf("priorities = %v, want the same reused rule", priorities)
	}
	if len(api.rules) != 1 {
		t.Fatalf("rules = %+v, want exactly one same-host rule", api.rules)
	}
	if api.createCalls != 1 {
		t.Fatalf("create calls = %d, want 1", api.createCalls)
	}
}

func TestEnsureRuleListenerLockPreventsDifferentHostsForSameProject(t *testing.T) {
	api := &fakeRuleAPI{}
	lock := newFakeHostLock()
	results := make(chan error, 2)
	var start sync.WaitGroup
	start.Add(2)
	for _, host := range []string{"one.example.com", "two.example.com"} {
		a := newTestAllocatorWithLock(t, api, lock, 10, 20, 5)
		go func() {
			start.Done()
			start.Wait()
			_, err := a.EnsureRule(context.Background(), "my-app", host, testTargetGroup)
			results <- err
		}()
	}
	var successes, conflicts int
	for i := 0; i < 2; i++ {
		err := <-results
		if err == nil {
			successes++
		} else if errors.Is(err, ErrHostConflict) {
			conflicts++
		} else {
			t.Fatalf("unexpected allocation error: %v", err)
		}
	}
	if successes != 1 || conflicts != 1 || len(api.rules) != 1 {
		t.Fatalf("successes=%d conflicts=%d rules=%+v, want one rule for project", successes, conflicts, api.rules)
	}
}
