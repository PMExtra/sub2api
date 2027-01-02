ALTER TABLE channel_model_pricing
    ADD COLUMN IF NOT EXISTS default_video_resolution VARCHAR(10) NOT NULL DEFAULT '';
