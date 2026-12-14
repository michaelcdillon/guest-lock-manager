-- One guest slot range shared by every lock (settings guest_slot_start/end;
-- absent = the top 10 slots of the smallest lock). The per-lock
-- managed_locks.guest_slot_start/end columns are no longer used.
--
-- total_slots_source: 'lock' when the lock reports its slot count (then it is
-- read-only), 'user' when entered by hand for a lock that doesn't.
ALTER TABLE managed_locks ADD COLUMN total_slots_source TEXT;
