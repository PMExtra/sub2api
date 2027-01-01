//go:build unit

package service

import (
	"context"
	"encoding/json"
	"errors"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/stretchr/testify/require"
)

type sessionOverridesRepo struct {
	UserGroupRateRepository
	override       *int
	calls, updates int
	err            error
}

func (r *sessionOverridesRepo) GetLimitsByUserAndGroup(context.Context, int64, int64) (*int, *int, error) {
	r.calls++
	return nil, r.override, r.err
}
func (r *sessionOverridesRepo) SyncGroupSessionOverrides(context.Context, int64, []GroupSessionOverrideInput) error {
	r.updates++
	return r.err
}
func (r *sessionOverridesRepo) ListUserSessionLimits(context.Context, int64) ([]UserGroupSessionStatus, error) {
	zero := 0
	return []UserGroupSessionStatus{{GroupID: 7, MaxSessions: 1, Override: &zero}, {GroupID: 8, Override: r.override}, {GroupID: 9, MaxSessions: 2}}, nil
}

type sessionTestCache struct {
	SessionLimitCache
	renews, finishes, reserves atomic.Int32
	denied                     bool
	err                        error
	last                       SessionDelivery
	limits                     map[int64]int
}

func (c *sessionTestCache) UpdateUserSession(ctx context.Context, l SessionLease, op string, d SessionDelivery) (SessionDecision, error) {
	if ctx.Err() != nil {
		return SessionDecision{}, ctx.Err()
	}
	if !d.At.IsZero() {
		c.last = d
	}
	switch op {
	case "reserve":
		c.reserves.Add(1)
		if c.denied {
			return SessionDecision{Count: l.Limit, RetryAfter: 3}, nil
		}
	case "renew":
		c.renews.Add(1)
	case "finish":
		c.finishes.Add(1)
	}
	return SessionDecision{}, c.err
}
func (c *sessionTestCache) UserSessionUsage(_ context.Context, _ int64, limits map[int64]int) (map[int64]*SessionUsage, error) {
	c.limits = limits
	return map[int64]*SessionUsage{8: {Confirmed: 1, Reserved: 2, RetryAfter: 8}}, c.err
}

func TestUserSessionConfig(t *testing.T) {
	ctx := context.Background()
	groupID := int64(7)
	key := &APIKey{ID: 17, UserID: 42, User: &User{ID: 42}, GroupID: &groupID, Group: &Group{ID: groupID}}
	zero, high, low := 0, 8, 1
	for _, tc := range []struct {
		base     int
		override *int
		want     int
	}{{0, nil, 0}, {0, &high, 8}, {5, nil, 5}, {5, &zero, 0}, {5, &high, 8}, {5, &low, 1}} {
		key.Group.MaxSessions = tc.base
		repo := &sessionOverridesRepo{override: tc.override}
		auth := &APIKeyService{userGroupRateRepo: repo}
		entry := APIKeyAuthCacheEntry{Snapshot: auth.snapshotFromAPIKey(ctx, key)}
		data, err := json.Marshal(entry)
		require.NoError(t, err)
		var loaded APIKeyAuthCacheEntry
		require.NoError(t, json.Unmarshal(data, &loaded))
		k, used, err := auth.applyAuthCacheEntry("key", &loaded)
		require.NoError(t, err)
		require.True(t, used)
		cache := &sessionTestCache{}
		gateway := &GatewayService{sessionLimitCache: cache, userGroupRateRepo: repo}
		sessionCtx, finish := gateway.WithUserSession(ctx, 42, k, "private", nil)
		q := sessionFrom(sessionCtx)
		if tc.want == 0 {
			require.Nil(t, q)
		} else {
			require.NotNil(t, q)
			require.Equal(t, tc.want, q.lease.Limit)
			require.NotContains(t, q.lease.Member, "private")
		}
		finish()
		require.Equal(t, 1, repo.calls)
		require.Zero(t, cache.reserves.Load())
		loaded.Snapshot.Version--
		_, used, _ = auth.applyAuthCacheEntry("key", &loaded)
		require.False(t, used)
	}
	repo := &sessionOverridesRepo{err: errors.New("unavailable")}
	gateway := &GatewayService{sessionLimitCache: &sessionTestCache{}, userGroupRateRepo: repo}
	c, finish := gateway.WithUserSession(ctx, 42, key, "private", nil)
	require.Nil(t, sessionFrom(c))
	finish()
	repo.err = nil
	repo.override = &high
	c, finish = gateway.WithUserSession(ctx, 42, key, "private", nil)
	require.Equal(t, 8, sessionFrom(c).lease.Limit)
	finish()
	require.Equal(t, 2, repo.calls)
}

func TestUserSessionLifecycle(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	a := &Account{Type: AccountTypeOAuth, Platform: PlatformAnthropic}
	b := &Account{Type: AccountTypeSetupToken, Platform: PlatformAnthropic, Extra: map[string]any{"session_idle_timeout_minutes": 3}}
	exempt := &Account{Type: AccountTypeAPIKey, Platform: PlatformAnthropic}
	cache := &sessionTestCache{}
	q := &userSession{cache: cache, lease: SessionLease{TTL: 90 * time.Millisecond}}
	require.True(t, q.allows(ctx, exempt))
	require.Zero(t, cache.reserves.Load())
	require.True(t, q.allows(ctx, a))
	require.True(t, q.allows(ctx, b))
	require.Eventually(t, func() bool { return cache.renews.Load() >= 4 }, 2*time.Second, 10*time.Millisecond)
	q.delivered(ctx, a)
	q.delivered(ctx, b)
	q.delivered(ctx, exempt)
	cancel()
	q.delivered(ctx, a)
	q.finish()
	q.finish()
	require.EqualValues(t, 1, cache.reserves.Load())
	require.EqualValues(t, 1, cache.finishes.Load())
	require.Equal(t, 3*time.Minute, cache.last.Idle)
	for _, deny := range []bool{true, false} {
		cache = &sessionTestCache{denied: deny, err: errors.New("redis unavailable")}
		q = &userSession{cache: cache, lease: SessionLease{TTL: time.Minute}}
		require.Equal(t, !deny, q.allows(context.Background(), a))
		require.Equal(t, !deny, q.allows(context.Background(), b))
		require.True(t, q.allows(context.Background(), exempt))
		q.finish()
		require.EqualValues(t, 1, cache.reserves.Load())
		require.Zero(t, cache.finishes.Load())
	}
}

func TestUserSessionNoDelivery(t *testing.T) {
	for _, body := range []string{
		`{"choices":[{"message":{"content":[]}}]}`,
		`{"content":[{"type":"text","text":""}],"usage":{"output_tokens":12}}`,
		`{"output":[],"usage":{"output_tokens":12}}`,
		`{"content":[{"type":"text","text":"failed"}],"error":{"message":"failure"}}`,
	} {
		require.False(t, bufferedSessionOutput([]byte(body)))
	}
	cache := &sessionTestCache{}
	ctx, cancel := context.WithCancel(context.Background())
	q := &userSession{cache: cache, lease: SessionLease{TTL: time.Minute}}
	account := &Account{Platform: PlatformAnthropic, Type: AccountTypeOAuth}
	require.True(t, q.allows(ctx, account))
	q.delivered(ctx, &Account{Platform: PlatformAnthropic, Type: AccountTypeAPIKey})
	cancel()
	q.delivered(ctx, account)
	q.finish()
	require.Zero(t, cache.last)
	require.EqualValues(t, 1, cache.finishes.Load())
}

func TestUserSessionAdmin(t *testing.T) {
	ctx := context.Background()
	n, z, neg, over := 3, 0, -1, 2147483648
	repo := &sessionOverridesRepo{override: &n}
	invalidator := &authCacheInvalidatorStub{}
	cache := &sessionTestCache{err: errors.New("partial")}
	group := &Group{ID: 7, Name: "test", Platform: PlatformAnthropic, MaxSessions: 5}
	svc := &adminServiceImpl{userGroupRateRepo: repo, authCacheInvalidator: invalidator, userRepo: &rpmStatusUserRepoStub{user: &User{ID: 42}}, sessionCache: cache, groupRepo: &groupRepoStubForAdmin{getByID: group}}
	for _, entries := range [][]GroupSessionOverrideInput{nil, {{0, &n}}, {{42, &n}, {42, nil}}, {{42, &neg}}, {{42, &over}}} {
		require.Error(t, svc.BatchSetGroupSessionOverrides(ctx, 7, entries))
	}
	require.Zero(t, repo.updates)
	require.Empty(t, invalidator.groupIDs)
	require.NoError(t, svc.BatchSetGroupSessionOverrides(ctx, 7, []GroupSessionOverrideInput{{42, &z}, {43, nil}}))
	require.NoError(t, svc.BatchSetGroupSessionOverrides(ctx, 7, []GroupSessionOverrideInput{}))
	require.Equal(t, []int64{7, 7}, invalidator.groupIDs)
	status, err := svc.GetUserSessionStatus(ctx, 42)
	require.NoError(t, err)
	require.Equal(t, map[int64]int{8: 3, 9: 2}, cache.limits)
	require.Nil(t, status[0].Usage)
	require.Zero(t, status[0].Limit)
	require.Equal(t, 2, status[1].Usage.Reserved)
	require.Nil(t, status[2].Usage)
	require.Equal(t, 2, status[2].Limit)
	_, err = svc.UpdateGroup(ctx, 7, &UpdateGroupInput{})
	require.NoError(t, err)
	require.Equal(t, 5, group.MaxSessions)
	_, err = svc.UpdateGroup(ctx, 7, &UpdateGroupInput{MaxSessions: &z})
	require.NoError(t, err)
	require.Zero(t, group.MaxSessions)
	svc.cfg = &config.Config{RunMode: config.RunModeSimple}
	require.Error(t, svc.BatchSetGroupSessionOverrides(ctx, 7, []GroupSessionOverrideInput{}))
	_, err = svc.GetUserSessionStatus(ctx, 42)
	require.Error(t, err)
}
