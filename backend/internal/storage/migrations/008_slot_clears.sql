-- Slots the user chose to clear on the slot map that hold a code the add-on
-- doesn't manage (known or hidden). A row stays until the lock confirms the
-- slot is empty; status 'failed' keeps the error for the user to retry.
CREATE TABLE lock_slot_clears (
    lock_id TEXT NOT NULL,
    slot_number INTEGER NOT NULL,
    status TEXT NOT NULL DEFAULT 'pending',
    last_error TEXT,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (lock_id, slot_number),
    FOREIGN KEY (lock_id) REFERENCES managed_locks(id) ON DELETE CASCADE
);
