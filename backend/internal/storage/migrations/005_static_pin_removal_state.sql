-- Two-phase removal: a static PIN being deleted, or a lock being unassigned
-- from one, stays in the database until its code is confirmed cleared from
-- the lock, so the UI can show progress and failures can be retried.
ALTER TABLE static_pins ADD COLUMN deleting INTEGER NOT NULL DEFAULT 0;
ALTER TABLE static_pin_locks ADD COLUMN removing INTEGER NOT NULL DEFAULT 0;
ALTER TABLE static_pin_locks ADD COLUMN last_error TEXT;
