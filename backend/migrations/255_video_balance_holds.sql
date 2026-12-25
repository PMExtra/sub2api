-- Active tasks outlive the HTTP request and Redis ownership cache.
CREATE TABLE IF NOT EXISTS video_balance_holds (
    id BIGSERIAL PRIMARY KEY,
    user_id BIGINT NOT NULL,
    api_key_id BIGINT NOT NULL,
    group_id BIGINT NOT NULL,
    account_id BIGINT,
    task_id TEXT,
    amount NUMERIC(20,8) NOT NULL CHECK (amount > 0),
    actual_cost NUMERIC(20,8),
    pending JSONB NOT NULL DEFAULT '{}',
    state TEXT NOT NULL DEFAULT 'submitting' CHECK (state IN ('submitting','active','captured','released')),
    created_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    next_poll_at TIMESTAMPTZ NOT NULL DEFAULT NOW() + INTERVAL '1 hour',
    UNIQUE (api_key_id, task_id)
);
CREATE INDEX IF NOT EXISTS video_holds_due ON video_balance_holds(next_poll_at)
    WHERE state IN ('submitting','active');
CREATE INDEX IF NOT EXISTS video_holds_user ON video_balance_holds(user_id)
    WHERE state IN ('submitting','active');
