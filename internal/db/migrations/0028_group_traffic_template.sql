ALTER TABLE permission_groups ADD COLUMN transfer_enable INTEGER NOT NULL DEFAULT 0;
ALTER TABLE permission_groups ADD COLUMN traffic_reset_mode TEXT NOT NULL DEFAULT 'none'
    CHECK (traffic_reset_mode IN ('none', 'monthly_calendar', 'monthly_anniversary', 'yearly'));
ALTER TABLE permission_groups ADD COLUMN speed_limit INTEGER NOT NULL DEFAULT 0;
ALTER TABLE permission_groups ADD COLUMN device_limit INTEGER NOT NULL DEFAULT 0;

ALTER TABLE users ADD COLUMN traffic_source TEXT NOT NULL DEFAULT 'custom'
    CHECK (traffic_source IN ('custom', 'group'));

DELETE FROM user_groups WHERE rowid IN (
    SELECT ug.rowid FROM user_groups ug
    JOIN user_groups keep
      ON keep.user_id = ug.user_id
     AND (keep.created_at < ug.created_at
          OR (keep.created_at = ug.created_at AND keep.group_id < ug.group_id))
);

CREATE UNIQUE INDEX idx_user_groups_user ON user_groups (user_id);
