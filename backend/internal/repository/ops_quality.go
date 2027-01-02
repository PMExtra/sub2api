package repository

import (
	"context"
	"database/sql"
	"encoding/json"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/lib/pq"
)

var _ service.QualityRepository = (*opsRepository)(nil)

const qualityScope = `a.deleted_at IS NULL AND a.platform='openai' AND a.type IN ('oauth','setup-token')
 AND a.parent_account_id IS NULL AND (a.extra->'synthetic_ui_test') IS DISTINCT FROM 'true'::jsonb
 AND ($1::bigint IS NULL OR EXISTS(SELECT 1 FROM account_groups g WHERE g.account_id=a.id AND g.group_id=$1))`

// Claim atomically across replicas, using database time to avoid clock skew.
func (r *opsRepository) ClaimPassiveQuality(ctx context.Context, id int64, minutes int) (bool, error) {
	result, err := r.db.ExecContext(ctx, `INSERT INTO openai_quality_state(account_id,last_passive_at)
 VALUES ($1,now()) ON CONFLICT(account_id) DO UPDATE SET last_passive_at=now()
 WHERE openai_quality_state.last_passive_at IS NULL OR openai_quality_state.last_passive_at <= now()-$2 * interval '1 minute'`, id, minutes)
	if err != nil {
		return false, err
	}
	n, err := result.RowsAffected()
	return n == 1, err
}

func (r *opsRepository) SaveQualityReport(ctx context.Context, id int64, report service.QualityReport) error {
	raw, err := json.Marshal(report)
	if err != nil {
		return err
	}
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	// Serialize concurrent completions on the account first, then read the
	// preceding outcome under READ COMMITTED, including an initially absent row.
	result, err := tx.ExecContext(ctx, `UPDATE accounts SET extra=jsonb_set(COALESCE(extra,'{}'::jsonb),'{openai_quality_check}',$2::jsonb),updated_at=now()
 WHERE id=$1 AND deleted_at IS NULL`, id, string(raw))
	if err != nil {
		return err
	}
	if n, err := result.RowsAffected(); err != nil {
		return err
	} else if n == 0 {
		return sql.ErrNoRows
	}
	if _, err = tx.ExecContext(ctx, `INSERT INTO openai_quality_history(account_id,checked_at,source,status,newly_degraded,report)
 VALUES($1,clock_timestamp(),$2,$3,$3='degraded' AND
 (SELECT outcome FROM openai_quality_state WHERE account_id=$1) IS DISTINCT FROM 'degraded',$4::jsonb)`, id, report.Source, report.Status, string(raw)); err != nil {
		return err
	}
	if report.Status == "healthy" || report.Status == "degraded" {
		if _, err = tx.ExecContext(ctx, `INSERT INTO openai_quality_state(account_id,outcome) VALUES($1,$2)
 ON CONFLICT(account_id) DO UPDATE SET outcome=EXCLUDED.outcome`, id, report.Status); err != nil {
			return err
		}
	}
	return tx.Commit()
}

func (r *opsRepository) QualitySummary(ctx context.Context, group *int64) (service.QualitySummary, error) {
	var s service.QualitySummary
	err := r.db.QueryRowContext(ctx, `SELECT count(*), count(*) FILTER(WHERE q.outcome='healthy'),count(*) FILTER(WHERE q.outcome='degraded')
 FROM accounts a LEFT JOIN openai_quality_state q ON q.account_id=a.id WHERE `+qualityScope, group).Scan(&s.Total, &s.Healthy, &s.Degraded)
	return s, err
}

func (r *opsRepository) QualityHistory(ctx context.Context, f *service.OpsDashboardFilter, step int) ([]service.QualityBucket, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT floor(extract(epoch FROM h.checked_at-$2::timestamptz)/$4)::int,
 count(*) FILTER(WHERE h.status='healthy'),count(*) FILTER(WHERE h.status='degraded'),
 count(*) FILTER(WHERE h.status='inconclusive'),count(*) FILTER(WHERE h.status='failed'),
 count(*) FILTER(WHERE h.newly_degraded),count(*) FILTER(WHERE h.source='passive')
 FROM openai_quality_history h JOIN accounts a ON h.account_id=a.id
 WHERE `+qualityScope+` AND h.checked_at >= $2 AND h.checked_at < $3 GROUP BY 1 ORDER BY 1`, f.GroupID, f.StartTime, f.EndTime, step)
	if err != nil {
		return nil, err
	}
	defer func() { _ = rows.Close() }()
	out := []service.QualityBucket{}
	for rows.Next() {
		var b service.QualityBucket
		if err = rows.Scan(&b.Index, &b.Healthy, &b.Degraded, &b.Inconclusive, &b.Failed, &b.New, &b.Passive); err != nil {
			return nil, err
		}
		out = append(out, b)
	}
	return out, rows.Err()
}

func (r *opsRepository) QualityDiscoveries(ctx context.Context, group *int64, start, end time.Time) (int64, []int64, error) {
	var count int64
	var ids pq.Int64Array
	err := r.db.QueryRowContext(ctx, `SELECT count(*),(array_agg(id ORDER BY id))[1:20] FROM (
 SELECT DISTINCT a.id FROM openai_quality_history h JOIN accounts a ON a.id=h.account_id
 WHERE `+qualityScope+` AND h.newly_degraded AND h.checked_at >= $2 AND h.checked_at < $3) found`, group, start, end).Scan(&count, &ids)
	return count, ids, err
}
