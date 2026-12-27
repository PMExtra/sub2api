//go:build integration

package repository

import (
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func TestVideoHoldFreeTaskAndConcurrencyExpiry(t *testing.T) {
	ctx := t.Context()
	user := mustCreateUser(t, testEntClient(t), &service.User{Balance: 10, Concurrency: 1})
	r := &usageBillingRepository{db: integrationDB}
	t.Cleanup(func() {
		_, err := integrationDB.Exec("DELETE FROM video_balance_holds WHERE user_id=$1", user.ID)
		require.NoError(t, err)
	})
	free := &service.VideoHold{UserID: user.ID, KeyID: 1}
	require.NoError(t, r.ReserveVideoHold(ctx, free))
	free.TaskID, free.AccountID = "free", 9
	require.NoError(t, r.BindVideoHold(ctx, free))
	paid := &service.VideoHold{UserID: user.ID, KeyID: 2, Amount: 2}
	require.ErrorIs(t, r.ReserveVideoHold(ctx, paid), service.ErrVideoPendingLimit)
	_, err := integrationDB.ExecContext(ctx, "UPDATE video_balance_holds SET created_at=now()-interval '25 hours' WHERE id=$1", free.ID)
	require.NoError(t, err)
	require.NoError(t, r.ReserveVideoHold(ctx, paid))
	require.ErrorIs(t, r.ReserveVideoHold(ctx, &service.VideoHold{UserID: user.ID, KeyID: 3}), service.ErrVideoPendingLimit)
	paid.State, paid.ReleaseReason = "submitting", "submission_timeout"
	require.NoError(t, r.ReleaseVideoHold(ctx, paid))
	require.NoError(t, r.ReleaseVideoHold(ctx, paid))
	free.ReleaseReason = "task_timeout"
	require.NoError(t, r.ReleaseVideoHold(ctx, free))
	late, err := r.SaveVideoCompletion(ctx, free, service.VideoCompletion{VideoCount: 1})
	require.NoError(t, err)
	require.Nil(t, late)
	released, err := r.FindVideoHold(ctx, free.KeyID, free.TaskID)
	require.NoError(t, err)
	require.NotNil(t, released)
	require.Equal(t, "released", released.State)
	require.Equal(t, "task_timeout", released.ReleaseReason)
	require.Nil(t, released.Completion)
	var balance, frozen float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT balance,frozen_balance FROM users WHERE id=$1", user.ID).Scan(&balance, &frozen))
	require.Equal(t, 10.0, balance)
	require.Zero(t, frozen)
}

func TestVideoHoldEvidenceAndReleaseRace(t *testing.T) {
	ctx := t.Context()
	user := mustCreateUser(t, testEntClient(t), &service.User{Balance: 10, Concurrency: 1})
	r := &usageBillingRepository{db: integrationDB}
	h := &service.VideoHold{UserID: user.ID, KeyID: user.ID, Amount: 2, State: "submitting"}
	require.NoError(t, r.ReserveVideoHold(ctx, h))
	t.Cleanup(func() {
		_, err := integrationDB.Exec("DELETE FROM video_balance_holds WHERE user_id=$1", user.ID)
		require.NoError(t, err)
	})
	h.TaskID, h.AccountID = fmt.Sprintf("seedance:task-%d", h.ID), 9
	require.NoError(t, r.BindVideoHold(ctx, h))
	_, err := integrationDB.ExecContext(ctx, "UPDATE video_balance_holds SET next_poll_at=now()-interval '1 minute' WHERE id=$1", h.ID)
	require.NoError(t, err)
	claimed, err := r.ClaimVideoHold(ctx)
	require.NoError(t, err)
	require.NotNil(t, claimed)
	require.Equal(t, h.ID, claimed.ID)
	require.NoError(t, r.ScheduleVideoPoll(ctx, claimed, "upstream_404", 2, 4*time.Minute))
	require.NoError(t, r.ScheduleVideoPoll(ctx, claimed, "", 0, time.Minute))
	read := func() *service.VideoHold {
		got, err := r.FindVideoHold(ctx, h.KeyID, h.TaskID)
		require.NoError(t, err)
		require.NotNil(t, got)
		return got
	}
	current := read()
	require.Equal(t, 2, current.PollFailures)
	require.Equal(t, "upstream_404", current.LastErrorCode)
	initial := service.VideoCompletion{ObservedAt: time.Now().UTC(), SeedanceSucceeded: true}
	_, err = r.SaveVideoCompletion(ctx, h, initial)
	require.NoError(t, err)
	complete := service.VideoCompletion{ObservedAt: initial.ObservedAt.Add(time.Minute), SeedanceSucceeded: true, Usage: service.OpenAIUsage{OutputTokens: 100}}
	_, err = r.SaveVideoCompletion(ctx, h, complete)
	require.NoError(t, err)
	current = read()
	require.Equal(t, 100, current.Completion.Usage.OutputTokens)
	require.True(t, initial.ObservedAt.Equal(current.Completion.ObservedAt))
	// A stale poll attempting to release must lose to the durable success.
	h.ReleaseReason = "task_timeout"
	require.NoError(t, r.ReleaseVideoHold(ctx, h))
	require.Equal(t, "active", read().State)
	bill := func() error {
		_, err := r.Apply(ctx, &service.UsageBillingCommand{VideoHoldID: h.ID, RequestID: service.StableGrokVideoBillingRequestID(h.TaskID),
			UserID: user.ID, APIKeyID: h.KeyID, AccountID: h.AccountID, BalanceCost: 1.5})
		return err
	}
	results := make(chan error, 3)
	go func() { results <- bill() }()
	go func() { results <- bill() }()
	go func() { results <- r.ReleaseVideoHold(ctx, h) }()
	for range 3 {
		require.NoError(t, <-results)
	}
	require.Equal(t, "captured", read().State)
	var balance, frozen float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT balance,frozen_balance FROM users WHERE id=$1", user.ID).Scan(&balance, &frozen))
	require.Equal(t, 8.5, balance)
	require.Zero(t, frozen)
}

func TestVideoHoldConcurrentUserLimit(t *testing.T) {
	ctx := t.Context()
	user := mustCreateUser(t, testEntClient(t), &service.User{Balance: 100, Concurrency: 2})
	repo := &usageBillingRepository{db: integrationDB}
	t.Cleanup(func() {
		_, err := integrationDB.Exec("DELETE FROM video_balance_holds WHERE user_id=$1", user.ID)
		require.NoError(t, err)
	})
	reserve := func(key int64) error {
		return repo.ReserveVideoHold(ctx, &service.VideoHold{UserID: user.ID, KeyID: key, Amount: 1})
	}
	// Different keys race for the same two slots. Rejections must also roll back the wallet update.
	results := make(chan error, 8)
	for key := int64(1); key <= 8; key++ {
		go func(id int64) { results <- reserve(id) }(key)
	}
	accepted := 0
	for i := 0; i < 8; i++ {
		if err := <-results; err == nil {
			accepted++
		} else if !errors.Is(err, service.ErrVideoPendingLimit) {
			t.Errorf("unexpected reserve error %v", err)
		}
	}
	require.Equal(t, 2, accepted)
	var balance, frozen float64
	require.NoError(t, integrationDB.QueryRowContext(ctx, "SELECT balance,frozen_balance FROM users WHERE id=$1", user.ID).Scan(&balance, &frozen))
	require.Equal(t, 98.0, balance)
	require.Equal(t, 2.0, frozen)
	setLimit := func(n int) {
		_, err := integrationDB.ExecContext(ctx, "UPDATE users SET concurrency=$1 WHERE id=$2", n, user.ID)
		require.NoError(t, err)
	}
	setLimit(1)
	require.ErrorIs(t, reserve(9), service.ErrVideoPendingLimit)
	setLimit(3)
	require.NoError(t, reserve(9))
	require.ErrorIs(t, reserve(10), service.ErrVideoPendingLimit)
	for _, n := range []int{0, -1} {
		setLimit(n)
		require.NoError(t, reserve(10))
	}
}
