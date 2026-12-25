ALTER TABLE channel_model_pricing
    ADD COLUMN IF NOT EXISTS default_video_resolution VARCHAR(5) NOT NULL DEFAULT ''
    CHECK (default_video_resolution IN ('', '480p', '720p', '1080p', '4k'));
