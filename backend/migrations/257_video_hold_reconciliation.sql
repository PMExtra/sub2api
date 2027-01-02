-- Free wallet jobs still occupy a per-user task slot.
ALTER TABLE video_balance_holds
    DROP CONSTRAINT video_balance_holds_amount_check,
    ADD CONSTRAINT video_balance_holds_amount_check CHECK (
        (subscription_id IS NULL AND amount >= 0) OR
        (subscription_id IS NOT NULL AND subscription_id > 0 AND amount = 0)
    ),
    ADD COLUMN poll_failures INTEGER NOT NULL DEFAULT 0,
    ADD COLUMN last_error_code TEXT,
    ADD COLUMN release_reason TEXT,
    ADD COLUMN completion JSONB;
