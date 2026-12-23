-- Track 3-day inactivity check-in messages per subscription

ALTER TABLE subscriptions
    ADD COLUMN IF NOT EXISTS warned_inactive_at TIMESTAMPTZ;
