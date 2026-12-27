//go:build unit

package repository

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/pkg/pagination"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func videoMock(t *testing.T) (*usageBillingRepository, sqlmock.Sqlmock) {
	t.Helper()
	db, m, err := sqlmock.New()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, m.ExpectationsWereMet()); db.Close() })
	return &usageBillingRepository{db: db}, m
}

func TestVideoHoldInsufficientBalance(t *testing.T) {
	r, m := videoMock(t)
	m.ExpectBegin()
	m.ExpectQuery("UPDATE users.*balance >= ").WithArgs(2.5, 1).WillReturnError(sql.ErrNoRows)
	m.ExpectQuery("SELECT 1 FROM users").WithArgs(1).WillReturnRows(sqlmock.NewRows([]string{"exists"}).AddRow(1))
	m.ExpectRollback()
	require.ErrorIs(t, r.ReserveVideoHold(t.Context(), &service.VideoHold{UserID: 1, KeyID: 2, Amount: 2.5}), service.ErrInsufficientBalance)
}

func TestVideoHoldDuplicatePoll(t *testing.T) {
	r, m := videoMock(t)
	cmd := &service.UsageBillingCommand{VideoHoldID: 7, RequestID: "grok-video:seedance:abc", UserID: 1, APIKeyID: 2, AccountID: 3, BalanceCost: 2}
	cmd.Normalize()
	m.ExpectBegin()
	m.ExpectQuery("INSERT INTO usage_billing_dedup").WillReturnError(sql.ErrNoRows)
	m.ExpectQuery("SELECT request_fingerprint FROM usage_billing_dedup").WillReturnRows(sqlmock.NewRows([]string{"request_fingerprint"}).AddRow(cmd.RequestFingerprint))
	m.ExpectRollback()
	result, err := r.Apply(t.Context(), cmd)
	require.NoError(t, err)
	require.False(t, result.Applied)
}

func TestVideoHoldPendingUsage(t *testing.T) {
	db, m := newSQLMock(t)
	repo := &usageLogRepository{sql: db}
	m.ExpectQuery("FROM video_balance_holds WHERE state IN .* WHERE user_id = .* AND api_key_id = .* ORDER BY created_at DESC").WithArgs(2, 3, 10, 0).
		WillReturnRows(sqlmock.NewRows([]string{"id", "user", "key", "account", "group", "sub", "amount", "created", "request", "model", "original", "upstream", "endpoint", "mode", "type", "seconds", "total"}).
			AddRow(1, 2, 3, 4, 5, nil, 2.5, time.Now(), "grok-video:seedance:xyz", "video", "client-model", nil, nil, "video_token", 0, 86, 1))
	logs, page, err := repo.listPendingVideos(t.Context(), " WHERE user_id = $1 AND api_key_id = $2", []any{2, 3}, pagination.PaginationParams{Page: 1, PageSize: 10})
	require.NoError(t, err)
	require.EqualValues(t, 1, page.Total)
	require.Equal(t, "pending", logs[0].SettlementStatus)
	require.EqualValues(t, 86, logs[0].WaitSeconds)
	require.Equal(t, 2.5, logs[0].FrozenAmount)
	require.Zero(t, logs[0].ActualCost)
}

func TestVideoHoldSubscriptionReserve(t *testing.T) {
	r, m := videoMock(t)
	id := int64(9)
	m.ExpectBegin()
	m.ExpectQuery("SELECT id FROM users .*FOR UPDATE").WithArgs(1).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(1))
	m.ExpectQuery("INSERT INTO video_balance_holds.*u.concurrency <= 0 OR .*h.user_id = u.id AND h.state IN .* < u.concurrency").WithArgs(1, 2, 3, 0.0, id, sqlmock.AnyArg()).WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
	m.ExpectCommit()
	h := &service.VideoHold{UserID: 1, KeyID: 2, GroupID: 3, SubscriptionID: &id}
	require.NoError(t, r.ReserveVideoHold(t.Context(), h))
	require.EqualValues(t, 7, h.ID)
}

func TestVideoHoldSubscriptionCapture(t *testing.T) {
	r, m := videoMock(t)
	m.ExpectBegin()
	m.ExpectQuery("INSERT INTO usage_billing_dedup").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(10))
	m.ExpectQuery("FROM usage_billing_dedup_archive").WillReturnError(sql.ErrNoRows)
	m.ExpectExec("UPDATE user_subscriptions").WithArgs(1.5, 9).WillReturnResult(sqlmock.NewResult(0, 1))
	m.ExpectQuery("UPDATE video_balance_holds SET state='captured'").WithArgs(7, 1, 2, 3, 1.5, 9).WillReturnRows(sqlmock.NewRows([]string{"amount", "task_id"}).AddRow(0, "seedance:abc"))
	m.ExpectCommit()
	id := int64(9)
	result, err := r.Apply(t.Context(), &service.UsageBillingCommand{VideoHoldID: 7, RequestID: "grok-video:seedance:abc", UserID: 1, APIKeyID: 2, AccountID: 3, SubscriptionID: &id, SubscriptionCost: 1.5})
	require.NoError(t, err)
	require.True(t, result.Applied)
	require.Nil(t, result.NewBalance)
}

func TestVideoHoldReserve(t *testing.T) {
	for _, limit := range []bool{false, true} {
		r, m := videoMock(t)
		m.ExpectBegin()
		m.ExpectQuery("UPDATE users.*balance >= ").WithArgs(2.5, 1).WillReturnRows(sqlmock.NewRows([]string{"balance", "frozen_balance"}).AddRow(0, 2.5))
		insert := m.ExpectQuery("INSERT INTO video_balance_holds.*u.concurrency <= 0 OR .*h.user_id = u.id AND h.state IN .* < u.concurrency").WithArgs(1, 2, 3, 2.5, nil, sqlmock.AnyArg())
		if limit {
			insert.WillReturnError(sql.ErrNoRows)
			m.ExpectRollback()
		} else {
			insert.WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(7))
			m.ExpectCommit()
		}
		h := &service.VideoHold{UserID: 1, KeyID: 2, GroupID: 3, Amount: 2.5}
		err := r.ReserveVideoHold(context.Background(), h)
		if limit {
			require.ErrorIs(t, err, service.ErrVideoPendingLimit)
		} else {
			require.NoError(t, err)
			require.EqualValues(t, 7, h.ID)
		}
	}
}

func TestVideoHoldReleaseOnce(t *testing.T) {
	r, m := videoMock(t)
	h := &service.VideoHold{ID: 7, UserID: 1, State: "active"}
	for i := 0; i < 2; i++ {
		m.ExpectBegin()
		release := m.ExpectQuery("UPDATE video_balance_holds SET state='released'.*completion IS NULL").WithArgs(7, 1, "active", h.ReleaseReason)
		if i == 0 {
			release.WillReturnRows(sqlmock.NewRows([]string{"amount"}).AddRow(3))
			m.ExpectQuery("UPDATE users SET balance").WithArgs(3.0, 0.0, 1).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(3))
			m.ExpectCommit()
		} else {
			release.WillReturnError(sql.ErrNoRows)
			m.ExpectRollback()
		}
		require.NoError(t, r.ReleaseVideoHold(context.Background(), h))
	}
}

func TestVideoHoldCaptureWithUsage(t *testing.T) {
	for _, actual := range []float64{0, 1, 4} {
		r, m := videoMock(t)
		m.ExpectBegin()
		m.ExpectQuery("INSERT INTO usage_billing_dedup").WillReturnRows(sqlmock.NewRows([]string{"id"}).AddRow(10))
		m.ExpectQuery("FROM usage_billing_dedup_archive").WillReturnError(sql.ErrNoRows)
		m.ExpectQuery("UPDATE video_balance_holds SET state='captured'").WithArgs(7, 1, 2, 3, actual, nil).WillReturnRows(sqlmock.NewRows([]string{"amount", "task_id"}).AddRow(3, "seedance:abc"))
		m.ExpectQuery("UPDATE users SET balance").WithArgs(3.0, actual, 1).WillReturnRows(sqlmock.NewRows([]string{"balance"}).AddRow(3 - actual))
		m.ExpectCommit()
		res, err := r.Apply(context.Background(), &service.UsageBillingCommand{VideoHoldID: 7, RequestID: "grok-video:seedance:abc", UserID: 1, APIKeyID: 2, AccountID: 3, BalanceCost: actual})
		require.NoError(t, err)
		require.True(t, res.Applied)
		require.Equal(t, 3-actual, *res.NewBalance)
		require.Equal(t, actual > 3, res.BalanceOverdrafted)
	}
}
