-- Record what was last written to each lock for a static PIN assignment, so
-- the scheduler can reconcile desired vs applied state instead of tracking it
-- in memory. Values: NULL (nothing known), 'set:<slot>:<code>', 'clear:<slot>'.
ALTER TABLE static_pin_locks ADD COLUMN applied_state TEXT;
