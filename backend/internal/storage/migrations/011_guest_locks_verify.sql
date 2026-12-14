-- guest_enabled: whether calendar guest codes go to this lock. Locks managed
-- before this migration keep getting them; newly discovered locks start off.
ALTER TABLE managed_locks ADD COLUMN guest_enabled INTEGER NOT NULL DEFAULT 1;

-- mismatch: set when a refresh read the slot back and found the lock doesn't
-- hold what was written; the scheduler leaves the slot alone until the user
-- asks for a re-write.
ALTER TABLE static_pin_locks ADD COLUMN mismatch TEXT;
