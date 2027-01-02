//go:build unit

package repository

import (
	"context"
	"database/sql"
	"fmt"
	"os"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/stretchr/testify/require"
)

func qualityTestDatabase(t *testing.T) *sql.DB {
	t.Helper()
	dsn := os.Getenv("QUALITY_TEST_DSN")
	if dsn == "" {
		t.Skip("set QUALITY_TEST_DSN to an isolated PostgreSQL instance")
	}
	base, err := sql.Open("postgres", dsn)
	require.NoError(t, err)
	t.Cleanup(func() { _ = base.Close() })
	schema := fmt.Sprintf("quality_test_%d", time.Now().UnixNano())
	_, err = base.Exec("CREATE SCHEMA " + schema)
	require.NoError(t, err)
	t.Cleanup(func() { _, _ = base.Exec("DROP SCHEMA " + schema + " CASCADE") })
	db, err := sql.Open("postgres", dsn+" search_path="+schema)
	require.NoError(t, err)
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestRetireScheduledQualityPostgres(t *testing.T) {
	db := qualityTestDatabase(t)
	apply := func(name string) {
		t.Helper()
		migration, err := os.ReadFile("../../migrations/" + name)
		require.NoError(t, err)
		_, err = db.Exec(string(migration))
		require.NoError(t, err)
	}
	_, err := db.Exec(`CREATE TABLE accounts(id bigint PRIMARY KEY, platform text DEFAULT 'openai', updated_at timestamptz, deleted_at timestamptz, temp_unschedulable_reason text, temp_unschedulable_until timestamptz DEFAULT now()+interval '30 minutes');
INSERT INTO accounts(id,temp_unschedulable_reason) VALUES
(1,'OpenAI quality check: top_p=0.98 and audio=none'),(2,'other cooldown'),(3,'OpenAI quality check: top_p=0.98 and audio=unsupported');`)
	require.NoError(t, err)
	apply("036_scheduler_outbox.sql")
	apply("066_add_scheduled_test_tables.sql")
	apply("070_add_scheduled_test_auto_recover.sql")
	apply("255_scheduled_openai_quality_checks.sql")
	_, err = db.Exec(`INSERT INTO scheduled_test_plans(account_id,quality_check,enabled,auto_recover) VALUES (1,true,true,false),(1,false,true,true),(2,true,false,false);
INSERT INTO scheduled_test_results(plan_id,response_text) VALUES(1,'archive'),(2,'keep');`)
	require.NoError(t, err)
	apply("260_retire_scheduled_quality_checks.sql")
	var ok bool
	require.NoError(t, db.QueryRow(`SELECT
 (SELECT count(*) FROM scheduled_test_plans)=1 AND
 (SELECT enabled AND auto_recover FROM scheduled_test_plans WHERE id=2) AND
 (SELECT response_text FROM scheduled_test_results)='keep' AND
 (SELECT count(*) FROM retired_quality_plans)=2 AND
 (SELECT results->0->>'response_text' FROM retired_quality_plans WHERE plan_id=1)='archive' AND
 (SELECT results FROM retired_quality_plans WHERE plan_id=3)='[]'::jsonb AND
 (SELECT count(*) FROM accounts WHERE temp_unschedulable_until IS NULL AND temp_unschedulable_reason IS NULL)=2 AND
 (SELECT temp_unschedulable_until IS NOT NULL FROM accounts WHERE id=2) AND
 (SELECT count(*) FROM scheduler_outbox WHERE event_type='account_changed' AND account_id IN (1,3))=2`).Scan(&ok))
	require.True(t, ok)
}

func TestQualityDiscoveryCursorPostgres(t *testing.T) {
	db := qualityTestDatabase(t)
	_, err := db.Exec(`CREATE TABLE ops_alert_rules(id bigint PRIMARY KEY, last_triggered_at timestamptz);
INSERT INTO ops_alert_rules(id) VALUES(1);
CREATE TABLE ops_alert_events(id bigserial PRIMARY KEY, rule_id bigint, severity text, status text,
 title text,description text,metric_value double precision,threshold_value double precision,dimensions jsonb,
 fired_at timestamptz,resolved_at timestamptz,email_sent boolean,created_at timestamptz);`)
	require.NoError(t, err)
	r := &opsRepository{db: db}
	ctx := context.Background()
	now := time.Now().UTC().Truncate(time.Minute)
	event := &service.OpsAlertEvent{RuleID: 1, Severity: "P2", Status: "firing", FiredAt: now.Add(15 * time.Second),
		Dimensions: map[string]any{"quality_through": now.Format(time.RFC3339)}}
	_, err = r.CreateAlertEvent(ctx, event)
	require.NoError(t, err)
	_, err = db.Exec("TRUNCATE ops_alert_events")
	require.NoError(t, err)
	_, err = r.CreateAlertEvent(ctx, event)
	require.ErrorIs(t, err, sql.ErrNoRows)
	previous := event.FiredAt
	event.FiredAt = event.FiredAt.Add(time.Minute)
	event.Dimensions["quality_through"] = now.Add(time.Minute).Format(time.RFC3339)
	_, err = r.CreateAlertEvent(ctx, event)
	require.ErrorIs(t, err, sql.ErrNoRows, "a stale evaluator must retry the next window")
	event.QualityPreviousTrigger = &previous
	_, err = r.CreateAlertEvent(ctx, event)
	require.NoError(t, err)
	event.Dimensions = nil
	_, err = r.CreateAlertEvent(ctx, event)
	require.NoError(t, err)
}

func TestQualityHistoryPostgres(t *testing.T) {
	db := qualityTestDatabase(t)
	_, err := db.Exec(`CREATE TABLE accounts(id bigint PRIMARY KEY, platform text DEFAULT 'openai',type text DEFAULT 'oauth',parent_account_id bigint,extra jsonb,updated_at timestamptz,deleted_at timestamptz);
 CREATE TABLE account_groups(group_id bigint,account_id bigint);
 INSERT INTO accounts(id,extra) VALUES(1,'{"keep":42}'),(2,'{"openai_quality_check":{"status":"degraded"}}'),(3,NULL),(4,'{"synthetic_ui_test":true}');
 INSERT INTO accounts(id,parent_account_id) VALUES(5,1);
 INSERT INTO accounts(id,type) VALUES(6,'apikey');
 INSERT INTO account_groups VALUES (9,1),(10,1),(10,2);`)
	require.NoError(t, err)
	migration, err := os.ReadFile("../../migrations/259_openai_quality_history.sql")
	require.NoError(t, err)
	_, err = db.Exec(string(migration))
	require.NoError(t, err)
	ctx := context.Background()
	r := &opsRepository{db: db}
	var wg sync.WaitGroup
	var claims atomic.Int32
	for range 6 {
		wg.Go(func() {
			ok, err := r.ClaimPassiveQuality(ctx, 1, 30)
			if err != nil {
				t.Error(err)
			}
			if ok {
				claims.Add(1)
			}
			if err = r.SaveQualityReport(ctx, 1, service.QualityReport{Source: "passive", Status: "degraded"}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	require.EqualValues(t, 1, claims.Load())
	for _, status := range []string{"failed", "inconclusive", "degraded", "healthy", "degraded"} {
		require.NoError(t, r.SaveQualityReport(ctx, 1, service.QualityReport{Source: "manual", Status: status}))
	}
	require.NoError(t, r.SaveQualityReport(ctx, 2, service.QualityReport{Source: "manual", Status: "degraded"}))
	require.Error(t, r.SaveQualityReport(ctx, 1, service.QualityReport{Source: "invalid", Status: "healthy"}))
	var kept, status string
	require.NoError(t, db.QueryRow("SELECT extra->>'keep',extra->'openai_quality_check'->>'status' FROM accounts WHERE id=1").Scan(&kept, &status))
	require.Equal(t, "42", kept)
	require.Equal(t, "degraded", status)
	all, err := r.QualitySummary(ctx, nil)
	require.NoError(t, err)
	require.Equal(t, service.QualitySummary{Total: 3, Degraded: 2}, all)
	group := int64(9)
	summary, err := r.QualitySummary(ctx, &group)
	require.NoError(t, err)
	require.Equal(t, service.QualitySummary{Total: 1, Degraded: 1}, summary)
	f := &service.OpsDashboardFilter{StartTime: time.Now().Add(-time.Minute), EndTime: time.Now().Add(time.Minute), GroupID: &group}
	buckets, err := r.QualityHistory(ctx, f, 180)
	require.NoError(t, err)
	require.Equal(t, []service.QualityBucket{{Healthy: 1, Degraded: 8, Failed: 1, Inconclusive: 1, New: 2, Passive: 6}}, buckets)
	n, ids, err := r.QualityDiscoveries(ctx, nil, f.StartTime, f.EndTime)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
	require.Equal(t, []int64{1}, ids)
}
