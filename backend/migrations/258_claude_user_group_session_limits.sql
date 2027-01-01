ALTER TABLE groups
    ADD COLUMN IF NOT EXISTS max_sessions integer NOT NULL DEFAULT 0 CHECK (max_sessions >= 0);

ALTER TABLE user_group_rate_multipliers
    ADD COLUMN IF NOT EXISTS max_sessions_override integer NULL CHECK (max_sessions_override >= 0);

COMMENT ON COLUMN groups.max_sessions IS '每个用户在该分组的 Claude 活跃会话上限，0 不限制';
COMMENT ON COLUMN user_group_rate_multipliers.max_sessions_override IS '专属 Claude 会话上限，NULL 继承，0 不限制';
