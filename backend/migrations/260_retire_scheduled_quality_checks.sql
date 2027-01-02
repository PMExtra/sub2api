-- Preserve old plans and results outside the scheduler. Simply dropping the
-- flags would turn every enabled quality plan into a connectivity test.
CREATE TABLE retired_quality_plans (
    plan_id BIGINT PRIMARY KEY,
    account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    plan JSONB NOT NULL,
    results JSONB NOT NULL
);

LOCK TABLE scheduled_test_plans, scheduled_test_results IN ACCESS EXCLUSIVE MODE;
INSERT INTO retired_quality_plans (plan_id, account_id, plan, results)
SELECT p.id, p.account_id, to_jsonb(p),
       COALESCE((SELECT jsonb_agg(to_jsonb(r) ORDER BY r.id)
                 FROM scheduled_test_results r WHERE r.plan_id = p.id), '[]'::jsonb)
FROM scheduled_test_plans p WHERE p.quality_check;

-- The foreign key cascades only to results belonging to archived plans.
DELETE FROM scheduled_test_plans WHERE quality_check;
ALTER TABLE scheduled_test_plans
    DROP COLUMN quality_check,
    DROP COLUMN pause_on_degradation;

-- Only the two exact reasons written by the retired runner are ours.
WITH cleared AS (
    UPDATE accounts
    SET temp_unschedulable_until = NULL, temp_unschedulable_reason = NULL, updated_at = NOW()
    WHERE deleted_at IS NULL AND platform = 'openai'
      AND temp_unschedulable_reason IN (
          'OpenAI quality check: top_p=0.98 and audio=none',
          'OpenAI quality check: top_p=0.98 and audio=unsupported'
      )
    RETURNING id
)
INSERT INTO scheduler_outbox (event_type, account_id)
SELECT 'account_changed', id FROM cleared;
