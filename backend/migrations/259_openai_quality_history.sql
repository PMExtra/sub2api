-- The last conclusive outcome survives retention and inconclusive probes.
CREATE TABLE IF NOT EXISTS openai_quality_state (
    account_id BIGINT PRIMARY KEY REFERENCES accounts(id) ON DELETE CASCADE,
    outcome TEXT CHECK (outcome IN ('healthy','degraded')),
    last_passive_at TIMESTAMPTZ
);

-- Existing reports form a baseline. An upgrade must not generate new-discovery alerts.
INSERT INTO openai_quality_state (account_id, outcome)
SELECT id, extra->'openai_quality_check'->>'status'
FROM accounts
WHERE deleted_at IS NULL AND platform = 'openai'
  AND extra->'openai_quality_check'->>'status' IN ('healthy','degraded')
ON CONFLICT DO NOTHING;

CREATE TABLE IF NOT EXISTS openai_quality_history (
    id BIGSERIAL PRIMARY KEY,
    account_id BIGINT NOT NULL REFERENCES accounts(id) ON DELETE CASCADE,
    checked_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    source TEXT NOT NULL CHECK (source IN ('manual','passive')),
    status TEXT NOT NULL CHECK (status IN ('healthy','degraded','inconclusive','failed')),
    newly_degraded BOOLEAN NOT NULL,
    report JSONB NOT NULL
);
CREATE INDEX IF NOT EXISTS openai_quality_history_time ON openai_quality_history (checked_at);
CREATE INDEX IF NOT EXISTS openai_quality_history_discoveries ON openai_quality_history (checked_at, account_id) WHERE newly_degraded;
CREATE INDEX IF NOT EXISTS openai_quality_history_account ON openai_quality_history (account_id, checked_at DESC);
