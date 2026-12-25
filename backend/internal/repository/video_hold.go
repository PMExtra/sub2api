package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"

	"github.com/Wei-Shaw/sub2api/internal/service"
)

var _ service.VideoHoldRepository = (*usageBillingRepository)(nil)

func (r *usageBillingRepository) ReserveVideoHold(ctx context.Context, h *service.VideoHold) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	// The user update also serializes the pending count across gateway instances.
	if h.SubscriptionID != nil {
		var id int64
		err = tx.QueryRowContext(ctx, "SELECT id FROM users WHERE id=$1 AND deleted_at IS NULL FOR UPDATE", h.UserID).Scan(&id)
	} else {
		_, err = reserveUsageBillingBatchImageBalance(ctx, tx, &service.BatchImageBalanceHoldCommand{UserID: h.UserID, HoldAmount: h.Amount})
	}
	if errors.Is(err, service.ErrBatchImageInsufficientBalance) {
		return service.ErrInsufficientBalance
	}
	if err != nil {
		return err
	}
	data, err := json.Marshal(h.Pending)
	if err != nil {
		return err
	}
	// Read the current limit after acquiring the user lock. Count across all
	// keys and billing types, independently of short-lived HTTP slots.
	err = tx.QueryRowContext(ctx, `
 INSERT INTO video_balance_holds(user_id,api_key_id,group_id,amount,subscription_id,pending)
 SELECT u.id, $2, $3, $4, $5, $6::jsonb
 FROM users u
 WHERE u.id = $1 AND (u.concurrency <= 0 OR (
   SELECT count(*) FROM video_balance_holds h
   WHERE h.user_id = u.id AND h.state IN ('submitting','active')
 ) < u.concurrency)
 RETURNING id`, h.UserID, h.KeyID, h.GroupID, h.Amount, h.SubscriptionID, string(data)).Scan(&h.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrVideoPendingLimit
	}
	if err != nil {
		return err
	}
	return tx.Commit()
}

func (r *usageBillingRepository) BindVideoHold(ctx context.Context, h *service.VideoHold) error {
	data, err := json.Marshal(h.Pending)
	if err != nil {
		return err
	}
	return r.db.QueryRowContext(ctx, `UPDATE video_balance_holds SET task_id=$2,account_id=$3,pending=$4,
 state='active',updated_at=now(),next_poll_at=now()+interval '30 seconds'
 WHERE id=$1 AND (state='submitting' OR (state='active' AND task_id=$2 AND account_id=$3)) RETURNING state`,
		h.ID, h.TaskID, h.AccountID, string(data)).Scan(&h.State)
}

const videoFields = "v.id,v.user_id,v.api_key_id,v.group_id,coalesce(v.account_id,0),coalesce(v.task_id,''),v.state,v.pending,v.amount,v.subscription_id"

func scanVideoHold(row interface{ Scan(...any) error }) (*service.VideoHold, error) {
	h := new(service.VideoHold)
	var data []byte
	if err := row.Scan(&h.ID, &h.UserID, &h.KeyID, &h.GroupID, &h.AccountID, &h.TaskID, &h.State, &data, &h.Amount, &h.SubscriptionID); err != nil {
		return nil, err
	}
	return h, json.Unmarshal(data, &h.Pending)
}

func (r *usageBillingRepository) FindVideoHold(ctx context.Context, keyID int64, task string) (*service.VideoHold, error) {
	h, err := scanVideoHold(r.db.QueryRowContext(ctx, "SELECT "+videoFields+" FROM video_balance_holds v WHERE api_key_id=$1 AND task_id=$2", keyID, task))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return h, err
}

func (r *usageBillingRepository) ClaimVideoHold(ctx context.Context) (*service.VideoHold, error) {
	h, err := scanVideoHold(r.db.QueryRowContext(ctx, `WITH due AS (
 SELECT id FROM video_balance_holds WHERE state IN ('submitting','active') AND next_poll_at<=now()
 ORDER BY next_poll_at LIMIT 1 FOR UPDATE SKIP LOCKED)
 UPDATE video_balance_holds v SET next_poll_at=now()+CASE WHEN created_at < now()-interval '1 day'
 THEN interval '1 hour' ELSE interval '1 minute' END FROM due WHERE v.id=due.id RETURNING `+videoFields))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return h, err
}

func (r *usageBillingRepository) ReleaseVideoHold(ctx context.Context, h *service.VideoHold) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var amount float64
	err = tx.QueryRowContext(ctx, `UPDATE video_balance_holds SET state='released',updated_at=now()
 WHERE id=$1 AND user_id=$2 AND state=$3 AND state IN ('submitting','active') RETURNING amount`, h.ID, h.UserID, h.State).Scan(&amount)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if amount == 0 {
		return tx.Commit()
	}
	if _, err = adjustVideoBalance(ctx, tx, h.UserID, amount, 0); err != nil {
		return err
	}
	return tx.Commit()
}

// Called inside the usage deduplication and quota transaction.
func captureVideoHold(ctx context.Context, tx *sql.Tx, c *service.UsageBillingCommand) (float64, error) {
	var amount float64
	var task string
	err := tx.QueryRowContext(ctx, `UPDATE video_balance_holds SET state='captured',actual_cost=$5,updated_at=now()
 WHERE id=$1 AND user_id=$2 AND api_key_id=$3 AND account_id=$4 AND state='active' AND subscription_id IS NOT DISTINCT FROM $6::bigint
 RETURNING amount,task_id`, c.VideoHoldID, c.UserID, c.APIKeyID, c.AccountID, c.BalanceCost+c.SubscriptionCost, c.SubscriptionID).Scan(&amount, &task)
	if err != nil {
		return 0, err
	}
	if service.StableGrokVideoBillingRequestID(task) != c.RequestID {
		return 0, errors.New("video hold task mismatch")
	}
	if c.SubscriptionID != nil {
		return 0, nil
	}
	return adjustVideoBalance(ctx, tx, c.UserID, amount, c.BalanceCost)
}

func adjustVideoBalance(ctx context.Context, tx *sql.Tx, userID int64, amount, actual float64) (float64, error) {
	var balance float64
	err := tx.QueryRowContext(ctx, `UPDATE users SET balance=balance+$1::numeric-$2::numeric,
 frozen_balance=frozen_balance-$1,updated_at=now()
 WHERE id=$3 AND deleted_at IS NULL AND frozen_balance >= $1 RETURNING balance`, amount, actual, userID).Scan(&balance)
	return balance, err
}
