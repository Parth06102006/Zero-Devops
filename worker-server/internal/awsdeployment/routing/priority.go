package routing

import (
	"context"
	"errors"
	"fmt"
)

var (
	// ErrPriorityInUse is returned by RuleAPI.CreateRule when another actor won
	// the same ALB listener priority. It is the source of truth for external
	// races; priority conflicts are retried a bounded number of times.
	ErrPriorityInUse = errors.New("listener rule priority already in use")
	// ErrNoFreePriority means the configured band has no free legal priority.
	ErrNoFreePriority = errors.New("no free listener rule priority")
	// ErrIncompleteRules means ListRules returned a partial or inconsistent
	// view (for example duplicate priorities). Fail closed instead of
	// allocating against an unsafe picture.
	ErrIncompleteRules = errors.New("incomplete listener rule list")
	// ErrInvalidPriorityRange means the configured allocator band is illegal.
	ErrInvalidPriorityRange = errors.New("invalid listener priority range")
	// ErrInvalidListener means the allocator was not given a listener identity
	// for its host lock.
	ErrInvalidListener = errors.New("invalid listener identity")
	// ErrInvalidTargetGroup means the expected target-group identity is empty.
	ErrInvalidTargetGroup = errors.New("invalid target group identity")
	// ErrHostLock means the injected cross-process host lock is missing, could
	// not be acquired, or failed to release. No listener rule may be created
	// when the lock is unavailable.
	ErrHostLock = errors.New("host rule lock unavailable")
)

const (
	// MinListenerPriority and MaxListenerPriority are the ALB listener-rule
	// priority bounds.
	MinListenerPriority = 1
	// MaxListenerPriority is the highest supported ALB listener-rule priority.
	MaxListenerPriority = 50000
)

// Rule is one existing ALB listener rule. Project is the deployer ownership
// tag; an empty value means the rule is foreign and must not be reused.
// TargetGroup is the target-group identity the rule forwards to, and must match
// the target group derived for the same project before the rule is reused.
type Rule struct {
	Priority    int
	Host        string
	Project     string
	TargetGroup string
}

// RuleAPI is the bounded view of one shared ALB listener used by the allocator.
//
// ListRules MUST return every rule on the listener. Implementations must follow
// pagination internally; returning a partial page is a correctness bug and is
// treated as ErrIncompleteRules by callers that can observe it. CreateRule must
// return ErrPriorityInUse only when AWS rejects the priority at creation time.
// ALB permits several rules with the same host condition at distinct
// priorities, so CreateRule must not reject a host duplicate; the allocator's
// host lock and duplicate detection provide host uniqueness instead.
type RuleAPI interface {
	ListRules(ctx context.Context) ([]Rule, error)
	// CreateRule must tag the new rule with project as its deployer owner and
	// point it at targetGroup, so a later allocator can verify ownership.
	CreateRule(ctx context.Context, priority int, host, project, targetGroup string) error
}

// HostLock serializes all listener-rule changes for an entire listener across
// deployer processes. Locking per host is insufficient: two requests for
// different hosts of one project could race the one-host-per-project invariant.
//
// Lock MUST NOT return until the caller holds a lease that remains valid for
// the complete critical section: the full ListRules view, CreateRule, and every
// retry. Implementations used with AWS MUST provide distributed mutual
// exclusion across deployer processes (a renewable distributed lease covering
// the entire section, or an equivalent single-writer guarantee). A
// process-local mutex is NOT sufficient for AWS. A nil lock or any acquisition
// error is fail-closed: no rule may be created and no existing rule may be
// reused. A fake in-memory lock is only a test double.
type HostLock interface {
	Lock(ctx context.Context, listener string) (unlock func() error, err error)
}

// PriorityAllocator finds a free listener priority in [Min, Max], retrying
// against actual creation conflicts. Host rule creation is serialized by the
// injected HostLock for the whole list-then-create sequence; the priority
// retry remains necessary for actors outside that lock.
type PriorityAllocator struct {
	API         RuleAPI
	Listener    string
	Lock        HostLock
	Min         int
	Max         int
	MaxAttempts int
}

// NewPriorityAllocator validates the listener identity, host lock, band, and
// attempt budget. A missing lock is rejected so callers cannot accidentally
// allocate without cross-process serialization.
func NewPriorityAllocator(api RuleAPI, listener string, lock HostLock, minPriority, maxPriority, maxAttempts int) (*PriorityAllocator, error) {
	if api == nil {
		return nil, fmt.Errorf("%w: API is nil", ErrInvalidPriorityRange)
	}
	if listener == "" {
		return nil, fmt.Errorf("%w: listener is empty", ErrInvalidListener)
	}
	if lock == nil {
		return nil, fmt.Errorf("%w: HostLock is nil", ErrHostLock)
	}
	if minPriority < MinListenerPriority || maxPriority > MaxListenerPriority || minPriority > maxPriority {
		return nil, fmt.Errorf("%w: [%d,%d] must be inside [%d,%d]",
			ErrInvalidPriorityRange, minPriority, maxPriority, MinListenerPriority, MaxListenerPriority)
	}
	if maxAttempts < 1 {
		return nil, fmt.Errorf("%w: maxPriority attempts must be positive", ErrInvalidPriorityRange)
	}
	return &PriorityAllocator{API: api, Listener: listener, Lock: lock, Min: minPriority, Max: maxPriority, MaxAttempts: maxAttempts}, nil
}

// EnsureRule is idempotent: if a rule for host already exists and is owned by
// project and forwards to targetGroup, its priority is returned without
// creating anything. A foreign rule at the same host, a rule with a missing or
// different target group, or a rule already owned by this project at another
// host fails closed with ErrHostConflict. A pre-existing duplicate host is also
// a conflict rather than a reusable state. Allocation retries the whole
// list-then-create sequence on ErrPriorityInUse, bounded by MaxAttempts, while
// holding the HostLock for the listener/host across all attempts.
func (a *PriorityAllocator) EnsureRule(ctx context.Context, project, host, targetGroup string) (priority int, err error) {
	if err := ValidateProject(project); err != nil {
		return 0, err
	}
	if err := ValidateHostname(host); err != nil {
		return 0, err
	}
	if targetGroup == "" {
		return 0, fmt.Errorf("%w: identity is empty", ErrInvalidTargetGroup)
	}
	if a == nil || a.API == nil || a.Lock == nil || a.Listener == "" || a.Min < MinListenerPriority || a.Max > MaxListenerPriority || a.Min > a.Max ||
		a.MaxAttempts < 1 {
		return 0, fmt.Errorf("%w: allocator is not configured", ErrInvalidPriorityRange)
	}

	unlock, lockErr := a.Lock.Lock(ctx, a.Listener)
	if lockErr != nil {
		return 0, fmt.Errorf("%w: listener %q: %v", ErrHostLock, a.Listener, lockErr)
	}
	if unlock == nil {
		return 0, fmt.Errorf("%w: listener %q: lock returned no release function", ErrHostLock, a.Listener)
	}
	defer func() {
		if releaseErr := unlock(); releaseErr != nil {
			releaseWrapped := fmt.Errorf("%w: release listener %q: %v", ErrHostLock, a.Listener, releaseErr)
			if err == nil {
				priority = 0
				err = releaseWrapped
			} else {
				err = errors.Join(err, releaseWrapped)
			}
		}
	}()

	return a.ensureLockedRule(ctx, project, host, targetGroup)
}

func (a *PriorityAllocator) ensureLockedRule(ctx context.Context, project, host, targetGroup string) (int, error) {
	var lastConflict error
	for attempt := 0; attempt < a.MaxAttempts; attempt++ {
		if err := ctx.Err(); err != nil {
			return 0, err
		}
		rules, err := a.API.ListRules(ctx)
		if err != nil {
			return 0, fmt.Errorf("list listener rules: %w", err)
		}
		used, existingPriority, err := a.inspectRules(rules, project, host, targetGroup)
		if err != nil {
			return 0, err
		}
		if existingPriority != 0 {
			if err := checkHostlessPrecedence(rules, existingPriority); err != nil {
				return 0, err
			}
			return existingPriority, nil
		}

		priority, ok := freePriority(used, a.Min, a.Max)
		if !ok {
			return 0, fmt.Errorf("%w: no free priority in [%d,%d]", ErrNoFreePriority, a.Min, a.Max)
		}
		if err := checkHostlessPrecedence(rules, priority); err != nil {
			return 0, err
		}
		err = a.API.CreateRule(ctx, priority, host, project, targetGroup)
		if err == nil {
			return priority, nil
		}
		if !errors.Is(err, ErrPriorityInUse) {
			return 0, fmt.Errorf("create listener rule: %w", err)
		}
		lastConflict = err
	}
	return 0, fmt.Errorf("%w after %d attempts: %w", ErrPriorityInUse, a.MaxAttempts, lastConflict)
}

// inspectRules validates the complete rule list and reports used priorities
// plus an owned host rule if one already exists. Duplicate priorities mean the
// list is inconsistent; duplicate host conditions mean the listener already
// violates the one-rule-per-host invariant. ALB itself allows duplicate hosts,
// so this is detected here rather than assumed to be rejected by CreateRule.
func (a *PriorityAllocator) inspectRules(rules []Rule, project, host, targetGroup string) (map[int]struct{}, int, error) {
	used := make(map[int]struct{}, len(rules))
	seenHost := make(map[string]struct{}, len(rules))
	ownedHostPriority := 0
	ownsOtherHost := false

	for _, rule := range rules {
		if rule.Priority < MinListenerPriority || rule.Priority > MaxListenerPriority {
			return nil, 0, fmt.Errorf("%w: priority %d is outside [%d,%d]",
				ErrIncompleteRules, rule.Priority, MinListenerPriority, MaxListenerPriority)
		}
		if _, duplicate := used[rule.Priority]; duplicate {
			return nil, 0, fmt.Errorf("%w: duplicate priority %d", ErrIncompleteRules, rule.Priority)
		}
		used[rule.Priority] = struct{}{}
		// Rules without a host condition (for example path rules) consume a
		// priority but are not host-routing candidates.
		if rule.Host == "" {
			continue
		}
		if _, duplicate := seenHost[rule.Host]; duplicate {
			return nil, 0, fmt.Errorf("%w: host %q appears in more than one listener rule", ErrHostConflict, rule.Host)
		}
		seenHost[rule.Host] = struct{}{}

		if rule.Host == host {
			if rule.Project != project {
				return nil, 0, fmt.Errorf("%w: host %q is owned by %q, not %q",
					ErrHostConflict, host, rule.Project, project)
			}
			if rule.TargetGroup != targetGroup {
				return nil, 0, fmt.Errorf("%w: host %q targets target group %q, want %q",
					ErrHostConflict, host, rule.TargetGroup, targetGroup)
			}
			ownedHostPriority = rule.Priority
		}
		if rule.Project == project && rule.Host != host {
			ownsOtherHost = true
		}
	}
	if ownsOtherHost {
		return nil, 0, fmt.Errorf("%w: project %q already owns a different host rule", ErrHostConflict, project)
	}
	return used, ownedHostPriority, nil
}

// Hostless rules may match any host. Their other conditions are not modeled,
// so an earlier such rule could silently steal some traffic despite /version.
func checkHostlessPrecedence(rules []Rule, priority int) error {
	for _, rule := range rules {
		if rule.Host == "" && rule.Priority < priority {
			return fmt.Errorf("%w: hostless rule at priority %d shadows host rule %d", ErrHostConflict, rule.Priority, priority)
		}
	}
	return nil
}

func freePriority(used map[int]struct{}, minPriority, maxPriority int) (int, bool) {
	for priority := minPriority; priority <= maxPriority; priority++ {
		if _, taken := used[priority]; !taken {
			return priority, true
		}
	}
	return 0, false
}
