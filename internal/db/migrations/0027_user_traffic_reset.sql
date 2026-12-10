ALTER TABLE users ADD COLUMN traffic_reset_mode TEXT NOT NULL DEFAULT 'none'
    CHECK (traffic_reset_mode IN ('none', 'monthly_calendar', 'monthly_anniversary', 'yearly'));
ALTER TABLE users ADD COLUMN next_reset_at INTEGER;
ALTER TABLE users ADD COLUMN last_reset_at INTEGER;
ALTER TABLE users ADD COLUMN reset_count INTEGER NOT NULL DEFAULT 0;

CREATE INDEX idx_users_next_reset_at ON users (next_reset_at);
