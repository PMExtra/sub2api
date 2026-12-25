//go:build integration

package repository

import (
	"errors"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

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
