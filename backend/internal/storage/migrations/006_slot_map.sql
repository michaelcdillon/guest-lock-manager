-- Slot map: per-lock guest slot range, slot reservations, and explicit
-- permission to overwrite a slot that holds a code the add-on doesn't manage.

-- Inclusive range of slots used for calendar guest PINs. NULL = the top 10
-- slots of the lock (computed from total_slots).
ALTER TABLE managed_locks ADD COLUMN guest_slot_start INTEGER;
ALTER TABLE managed_locks ADD COLUMN guest_slot_end INTEGER;

-- Slots the add-on must never write (e.g. a code the lock hides).
CREATE TABLE lock_slot_reservations (
    lock_id TEXT NOT NULL,
    slot_number INTEGER NOT NULL,
    note TEXT,
    created_at DATETIME NOT NULL DEFAULT CURRENT_TIMESTAMP,
    PRIMARY KEY (lock_id, slot_number),
    FOREIGN KEY (lock_id) REFERENCES managed_locks(id) ON DELETE CASCADE
);

-- Set when the user allowed this assignment to overwrite whatever is in the slot.
ALTER TABLE static_pin_locks ADD COLUMN overwrite_ok INTEGER NOT NULL DEFAULT 0;
