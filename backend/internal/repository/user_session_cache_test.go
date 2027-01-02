package repository

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
)

func testUserSessionAtomicity(t *testing.T, client *redis.Client) {
	ctx := context.Background()
	cache := NewSessionLimitCache(client, 5)
	var accepted, denied atomic.Int32
	var wg sync.WaitGroup
	for i := range 100 {
		wg.Go(func() {
			l := service.SessionLease{UserID: 42, GroupID: 7, Limit: 5, Member: fmt.Sprint(i), Request: fmt.Sprint(i), TTL: time.Minute}
			d, err := cache.UpdateUserSession(ctx, l, "reserve", service.SessionDelivery{})
			if err != nil {
				t.Error(err)
				return
			}
			if d.RetryAfter == 0 {
				accepted.Add(1)
			} else if d.Count == 5 && d.RetryAfter <= 60 {
				denied.Add(1)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 5, accepted.Load())
	require.EqualValues(t, 95, denied.Load())
	usage, err := cache.UserSessionUsage(ctx, 42, map[int64]int{7: 5, 8: 1})
	require.NoError(t, err)
	require.Equal(t, 5, usage[7].Reserved)
	require.Zero(t, usage[8].Reserved)
	require.Zero(t, usage[7].Confirmed)

	// Independent requests for one logical session. A failing peer must
	// neither erase a success nor keep the slot after all requests fail.
	lease := service.SessionLease{UserID: 42, GroupID: 8, Limit: 2, Member: "shared", TTL: time.Minute}
	update := func(request, op string, idle time.Duration) {
		t.Helper()
		lease.Request = request
		d := service.SessionDelivery{}
		if idle > 0 {
			d = service.SessionDelivery{At: time.Now(), Idle: idle}
		}
		decision, err := cache.UpdateUserSession(ctx, lease, op, d)
		require.NoError(t, err)
		require.Equal(t, service.SessionDecision{}, decision)
	}
	check := func(confirmed, reserved int) {
		t.Helper()
		counts, err := cache.UserSessionUsage(ctx, 42, map[int64]int{8: 2})
		require.NoError(t, err)
		require.Equal(t, confirmed, counts[8].Confirmed)
		require.Equal(t, reserved, counts[8].Reserved)
	}
	update("a", "reserve", 0)
	update("b", "reserve", 0)
	check(0, 1)
	update("b", "finish", 0)
	update("a", "finish", 0)
	check(0, 0)
	update("c", "reserve", 0)
	update("d", "reserve", 0)
	update("c", "finish", 10*time.Minute)
	check(1, 0)
	update("d", "finish", 0)
	check(1, 0)
	lease.Member = "short"
	update("e", "reserve", 0)
	update("e", "finish", 3*time.Minute)
	check(2, 0)
	for _, key := range []string{userSessionKey(42, 8), userSessionKey(42, 8) + ":confirmed"} {
		ttl, err := client.PTTL(ctx, key).Result()
		require.NoError(t, err)
		require.Greater(t, ttl, 9*time.Minute)
	}

	usage, err = cache.UserSessionUsage(ctx, 43, map[int64]int{7: 5})
	require.NoError(t, err)
	require.Zero(t, usage[7].Reserved)
}

func TestUserSessionAtomicity(t *testing.T) {
	r := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	testUserSessionAtomicity(t, client)
}

func TestUserSessionDeadlines(t *testing.T) {
	ctx := context.Background()
	r := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: r.Addr()})
	t.Cleanup(func() { require.NoError(t, client.Close()) })
	cache := NewSessionLimitCache(client, 5)
	l := service.SessionLease{UserID: 42, GroupID: 7, Limit: 1, Member: "one", TTL: time.Minute}
	now := time.Unix(1800000000, 0)
	r.SetTime(now)
	advance := func(d time.Duration) { now = now.Add(d); r.SetTime(now) }
	update := func(id, op string, idle, age time.Duration) service.SessionDecision {
		l.Request = id
		delivery := service.SessionDelivery{}
		if idle > 0 {
			delivery = service.SessionDelivery{Idle: idle, At: time.Now().Add(-age)}
		}
		result, err := cache.UpdateUserSession(ctx, l, op, delivery)
		require.NoError(t, err)
		return result
	}
	reserve := func(id string) { require.Equal(t, service.SessionDecision{}, update(id, "reserve", 0, 0)) }
	usage := func(confirmed, reserved int) {
		counts, err := cache.UserSessionUsage(ctx, 42, map[int64]int{7: 1})
		require.NoError(t, err)
		require.Equal(t, confirmed, counts[7].Confirmed)
		require.Equal(t, reserved, counts[7].Reserved)
	}
	key := userSessionKey(42, 7)
	score := func() int64 { return int64(client.ZScore(ctx, key+":confirmed", "one").Val()) }
	reserve("a")
	reserve("a")
	reserve("b")
	usage(0, 1)
	update("a", "finish", 0, 0)
	usage(0, 1)
	update("b", "finish", 10*time.Minute, 0)
	usage(1, 0)
	original := score()
	advance(time.Minute)
	reserve("a2")
	reserve("b2")
	update("b2", "finish", 3*time.Minute, 0)
	shorter := score()
	require.Less(t, shorter, original)
	require.InDelta(t, now.Add(3*time.Minute).UnixMilli(), shorter, 10)
	update("a2", "finish", 10*time.Minute, 20*time.Second)
	require.Equal(t, shorter, score())
	require.True(t, update("a2", "finish", 15*time.Minute, 0).Lost)
	reserve("c")
	update("c", "finish", 0, 0)
	require.Equal(t, shorter, score())
	advance(160 * time.Second)
	reserve("d")
	advance(30 * time.Second)
	usage(0, 1)
	update("d", "finish", 0, 0)
	usage(0, 0)
	reserve("old")
	advance(time.Minute)
	usage(0, 0)
	reserve("new")
	require.True(t, update("old", "finish", time.Hour, 0).Lost)
	advance(45 * time.Second)
	update("new", "renew", 0, 0)
	advance(20 * time.Second)
	usage(0, 1)
	l.Member = "two"
	require.Equal(t, 40, update("other", "reserve", 0, 0).RetryAfter)
	l.Member = "one"
	update("new", "finish", 0, 0)
	usage(0, 0)
	// Eight live sessions plus stale records, including an exact boundary.
	for i := -50; i <= 8; i++ {
		require.NoError(t, client.ZAdd(ctx, key, redis.Z{Member: fmt.Sprint(i), Score: float64(now.UnixMilli() + int64(i)*10000)}).Err())
	}
	l.Limit = 5
	d := update("blocked", "reserve", 0, 0)
	require.Equal(t, 8, d.Count)
	require.Equal(t, 40, d.RetryAfter)
	l.Member = "8"
	reserve("existing")
	l.Member = "one"
	advance(40*time.Second - time.Millisecond)
	require.Equal(t, 1, update("blocked", "reserve", 0, 0).RetryAfter)
	advance(time.Millisecond)
	reserve("fresh")
}
