-- Lock activity seen by the add-on (Z-Wave notifications such as keypad or
-- manual lock/unlock, alarms, and lock/unlock commands sent from the add-on).
CREATE TABLE lock_events (
    id INTEGER PRIMARY KEY AUTOINCREMENT,
    lock_id TEXT NOT NULL,
    at DATETIME NOT NULL,
    kind TEXT NOT NULL,          -- 'access', 'alarm', 'power', 'command'
    label TEXT NOT NULL,         -- e.g. 'Keypad unlock operation'
    slot INTEGER,                -- user code slot, when the lock reports one
    FOREIGN KEY (lock_id) REFERENCES managed_locks(id) ON DELETE CASCADE
);
CREATE INDEX idx_lock_events_lock_at ON lock_events(lock_id, at DESC);
