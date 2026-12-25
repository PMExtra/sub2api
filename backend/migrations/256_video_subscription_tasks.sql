-- Subscription tasks use the same lifecycle without reserving wallet funds.
ALTER TABLE video_balance_holds
    ADD COLUMN IF NOT EXISTS subscription_id BIGINT,
    DROP CONSTRAINT IF EXISTS video_balance_holds_amount_check;
ALTER TABLE video_balance_holds ADD CONSTRAINT video_balance_holds_amount_check
    CHECK ((subscription_id IS NULL AND amount > 0) OR
           (subscription_id IS NOT NULL AND subscription_id > 0 AND amount = 0));
