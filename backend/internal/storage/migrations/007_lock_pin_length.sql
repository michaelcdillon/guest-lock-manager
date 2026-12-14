-- Code length the lock accepts, read from Z-Wave JS without radio traffic.
-- pin_length_source: 'config' = the lock's own setting (e.g. Schlage
-- "User Code PIN Length"), which it enforces exactly; 'codes' = inferred from
-- the codes on the lock. NULL = unknown.
ALTER TABLE managed_locks ADD COLUMN pin_length INTEGER;
ALTER TABLE managed_locks ADD COLUMN pin_length_source TEXT;
