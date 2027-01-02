package repository

import (
	"context"
	"database/sql"
	"errors"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

func (r *userGroupRateRepository) GetLimitsByUserAndGroup(ctx context.Context, userID, groupID int64) (rpm, sessions *int, err error) {
	err = scanSingleRow(ctx, r.sql, `SELECT rpm_override,max_sessions_override FROM user_group_rate_multipliers WHERE user_id=$1 AND group_id=$2`, []any{userID, groupID}, &rpm, &sessions)
	if errors.Is(err, sql.ErrNoRows) {
		err = nil
	}
	return
}

// Serialize replacements of the same group, including concurrent first inserts.
func (r *userGroupRateRepository) SyncGroupSessionOverrides(ctx context.Context, groupID int64, entries []service.GroupSessionOverrideInput) error {
	tx, err := r.beginTx(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	var id int64
	err = tx.QueryRowContext(ctx, `SELECT id FROM groups WHERE id=$1 AND deleted_at IS NULL FOR UPDATE`, groupID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return service.ErrGroupNotFound
	}
	if err != nil {
		return err
	}
	ids := make([]int64, 0, len(entries))
	keep := make([]int64, 0, len(entries))
	values := make([]int32, 0, len(entries))
	for _, e := range entries {
		ids = append(ids, e.UserID)
		if e.MaxSessionsOverride != nil {
			keep = append(keep, e.UserID)
			values = append(values, int32(*e.MaxSessionsOverride))
		}
	}
	if len(ids) > 0 {
		var count int
		if err = tx.QueryRowContext(ctx, `SELECT count(*) FROM users WHERE id=ANY($1) AND deleted_at IS NULL`, pq.Array(ids)).Scan(&count); err != nil {
			return err
		}
		if count != len(ids) {
			return infraerrors.BadRequest("INVALID_SESSION_USER", "Invalid or duplicate user ID")
		}
	}
	if _, err = tx.ExecContext(ctx, `UPDATE user_group_rate_multipliers SET max_sessions_override=NULL,updated_at=NOW()
 WHERE group_id=$1 AND max_sessions_override IS NOT NULL AND user_id <> ALL($2)`, groupID, pq.Array(keep)); err != nil {
		return err
	}
	if _, err = tx.ExecContext(ctx, `DELETE FROM user_group_rate_multipliers WHERE group_id=$1 AND rate_multiplier IS NULL AND rpm_override IS NULL AND max_sessions_override IS NULL`, groupID); err != nil {
		return err
	}
	if len(keep) > 0 {
		if _, err = tx.ExecContext(ctx, `INSERT INTO user_group_rate_multipliers (user_id,group_id,max_sessions_override,created_at,updated_at)
 SELECT uid,$1,lim,NOW(),NOW() FROM unnest($2::bigint[],$3::integer[]) AS data(uid,lim)
 ON CONFLICT (user_id,group_id) DO UPDATE SET max_sessions_override=EXCLUDED.max_sessions_override,updated_at=NOW()`, groupID, pq.Array(keep), pq.Array(values)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// Include groups with an override even before the user creates their first key.
func (r *userGroupRateRepository) ListUserSessionLimits(ctx context.Context, userID int64) ([]service.UserGroupSessionStatus, error) {
	rows, err := r.sql.QueryContext(ctx, `SELECT g.id,g.name,g.max_sessions,r.max_sessions_override FROM groups g
 LEFT JOIN user_group_rate_multipliers r ON r.group_id=g.id AND r.user_id=$1
 WHERE g.deleted_at IS NULL AND (r.max_sessions_override IS NOT NULL OR g.id IN
 (SELECT group_id FROM api_keys WHERE user_id=$1 AND deleted_at IS NULL)) ORDER BY g.id`, userID)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	result := make([]service.UserGroupSessionStatus, 0)
	for rows.Next() {
		var g service.UserGroupSessionStatus
		if err := rows.Scan(&g.GroupID, &g.GroupName, &g.MaxSessions, &g.Override); err != nil {
			return nil, err
		}
		result = append(result, g)
	}
	return result, rows.Err()
}
