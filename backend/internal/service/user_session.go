package service

import (
	"context"
	"crypto/sha256"
	"expvar"
	"fmt"
	"log/slog"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
)

type UserGroupSessionCache interface {
	UpdateUserSession(context.Context, SessionLease, string, SessionDelivery) (SessionDecision, error)
	UserSessionUsage(context.Context, int64, map[int64]int) (map[int64]*SessionUsage, error)
}

type SessionLease struct {
	UserID, GroupID int64
	Member, Request string
	Limit           int
	TTL             time.Duration
}
type SessionDelivery struct {
	At   time.Time
	Idle time.Duration
}
type SessionDecision struct {
	Count, RetryAfter int
	Lost              bool
}

type SessionLimitError struct{ Count, Limit, RetryAfter int }

func (e *SessionLimitError) Error() string {
	return fmt.Sprintf("Your active session limit has been reached (%d/%d). Continue an existing session or retry in approximately %d seconds.", e.Count, e.Limit, e.RetryAfter)
}

var sessionEvents = expvar.NewMap("claude_user_group_sessions")
var lastSessionWarning atomic.Int64

func sessionWarning(op string, err error) {
	sessionEvents.Add("degraded_"+op, 1)
	now, last := time.Now().Unix(), lastSessionWarning.Load()
	if now-last >= 30 && lastSessionWarning.CompareAndSwap(last, now) {
		slog.Warn("claude_user_group_sessions.degraded", "operation", op, "error", err)
	}
}

type userSessionKey struct{}

// The scheduler and response writer belong to the request goroutine. Only
// delivery and the signal channels are shared with the renewal worker.
type userSession struct {
	serving           *Account
	cache             UserGroupSessionCache
	lease             SessionLease
	local             func(*Account) bool
	checked           bool
	denied            *SessionLimitError
	stop, done, first chan struct{}
	once              sync.Once
	mu                sync.Mutex
	delivery          SessionDelivery
}

// WithMessagesSession excludes local responses before reserving a slot. OAuth
// and setup-token accounts share the channel default for web search emulation.
func (s *GatewayService) WithMessagesSession(ctx context.Context, userID int64, key *APIKey, hash string, req *ParsedRequest, intercept func() bool) (context.Context, func()) {
	var once sync.Once
	var emulated bool
	return s.WithUserSession(ctx, userID, key, hash, func(a *Account) bool {
		if a.IsInterceptWarmupEnabled() && intercept() {
			return true
		}
		once.Do(func() { emulated = s.shouldEmulateWebSearch(ctx, a, req.GroupID, req.Body.Bytes()) })
		return emulated
	})
}

// WithUserSession freezes the authenticated bucket before fallback or pool routing.
func (s *GatewayService) WithUserSession(ctx context.Context, userID int64, key *APIKey, hash string, local func(*Account) bool) (context.Context, func()) {
	skip := func() {}
	switch {
	case userID <= 0 || key == nil || key.User == nil:
		sessionEvents.Add("missing_user", 1)
		return ctx, skip
	case key.GroupID == nil || *key.GroupID <= 0 || key.Group == nil || key.Group.ID != *key.GroupID:
		sessionEvents.Add("missing_group", 1)
		return ctx, skip
	case hash == "":
		sessionEvents.Add("missing_session", 1)
		return ctx, skip
	}
	groupID := *key.GroupID
	var override *int
	if key.User.UserGroupRPMOverrideGroupID == groupID && key.User.ID == userID {
		override = key.User.UserGroupMaxSessionsOverride
	} else if s.userGroupRateRepo != nil {
		_, value, err := s.userGroupRateRepo.GetLimitsByUserAndGroup(ctx, userID, groupID)
		if err != nil {
			sessionWarning("override", err)
			return ctx, skip
		}
		override = value
	}
	limit := effectiveSessionLimit(key.Group.MaxSessions, override)
	if limit <= 0 {
		return ctx, skip
	}
	if s.sessionLimitCache == nil {
		sessionWarning("cache", fmt.Errorf("session cache unavailable"))
		return ctx, skip
	}
	q := &userSession{cache: s.sessionLimitCache, local: local, lease: SessionLease{
		UserID: userID, GroupID: groupID, Limit: limit, TTL: time.Minute,
		Member: fmt.Sprintf("%x", sha256.Sum256([]byte(hash))), Request: uuid.NewString(),
	}}
	return context.WithValue(ctx, userSessionKey{}, q), q.finish
}

func sessionFrom(ctx context.Context) *userSession {
	if ctx == nil {
		return nil
	}
	q, _ := ctx.Value(userSessionKey{}).(*userSession)
	return q
}

// Once denied, skip the remaining restricted pool before per-account checks.
func (q *userSession) blocked(a *Account) bool {
	return q != nil && q.denied != nil && a.IsAnthropicOAuthOrSetupToken() && (q.local == nil || !q.local(a))
}

// Run at the last eligibility gate, before any binding, registration or slot.
// One result covers all restricted candidates. Exempt candidates stay eligible.
func (q *userSession) allows(ctx context.Context, a *Account) bool {
	if q == nil || a == nil || !a.IsAnthropicOAuthOrSetupToken() {
		return true
	}
	if q.checked {
		return !q.blocked(a)
	}
	if q.local != nil && q.local(a) {
		return true
	}
	q.checked = true
	bounded, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	decision, err := q.cache.UpdateUserSession(bounded, q.lease, "reserve", SessionDelivery{})
	if err != nil {
		sessionWarning("reserve", err)
		return true
	}
	if decision.RetryAfter > 0 {
		q.denied = &SessionLimitError{decision.Count, q.lease.Limit, decision.RetryAfter}
		sessionEvents.Add("restricted_pool_full", 1)
		return false
	}
	sessionEvents.Add("reserved", 1)
	q.first = make(chan struct{}, 1)
	q.stop = make(chan struct{})
	q.done = make(chan struct{})
	go q.run()
	return true
}

func (q *userSession) delivered(ctx context.Context, account *Account) {
	if q == nil || q.stop == nil || ctx.Err() != nil || account == nil || !account.IsAnthropicOAuthOrSetupToken() {
		return
	}
	q.mu.Lock()
	first := q.delivery.At.IsZero()
	q.delivery = SessionDelivery{time.Now(), time.Duration(account.GetSessionIdleTimeoutMinutes()) * time.Minute}
	q.mu.Unlock()
	if first {
		q.first <- struct{}{}
	}
}

func (q *userSession) finish() {
	q.once.Do(func() {
		if q.stop != nil {
			close(q.stop)
			<-q.done
		}
	})
}

func (q *userSession) run() {
	defer close(q.done)
	ticker := time.NewTicker(q.lease.TTL / 3)
	defer ticker.Stop()
	var published time.Time
	for {
		op := "renew"
		select {
		case <-q.stop:
			op = "finish"
		case <-ticker.C:
		case <-q.first:
		}
		q.mu.Lock()
		d := q.delivery
		q.mu.Unlock()
		confirmed := !d.At.IsZero()
		if d.At.Equal(published) {
			d = SessionDelivery{}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		result, err := q.cache.UpdateUserSession(ctx, q.lease, op, d)
		cancel()
		switch {
		case err != nil:
			sessionWarning(op, err)
		case result.Lost:
			sessionEvents.Add("lease_lost", 1)
			return
		default:
			if !d.At.IsZero() {
				if published.IsZero() {
					sessionEvents.Add("confirmed", 1)
				}
				published = d.At
			}
			if op == "finish" && !confirmed {
				sessionEvents.Add("rolled_back", 1)
			}
		}
		if op == "finish" {
			return
		}
	}
}
