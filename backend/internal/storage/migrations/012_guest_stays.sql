-- Booking dates from the calendar (local dates, YYYY-MM-DD) and per-booking
-- early check-in / late checkout times (HH:MM, local; NULL = the Settings
-- default). valid_from/valid_until are computed from these.
ALTER TABLE guest_pins ADD COLUMN checkin_date TEXT;
ALTER TABLE guest_pins ADD COLUMN checkout_date TEXT;
ALTER TABLE guest_pins ADD COLUMN early_checkin TEXT;
ALTER TABLE guest_pins ADD COLUMN late_checkout TEXT;
-- The booking disappeared from its calendar before it ended.
ALTER TABLE guest_pins ADD COLUMN cancelled INTEGER NOT NULL DEFAULT 0;

-- The code the add-on last confirmed in this slot (NULL = nothing of ours).
ALTER TABLE guest_pin_locks ADD COLUMN applied_code TEXT;
UPDATE guest_pin_locks SET applied_code = (SELECT pin_code FROM guest_pins gp WHERE gp.id = guest_pin_id)
WHERE sync_status = 'synced' AND (SELECT status FROM guest_pins gp WHERE gp.id = guest_pin_id) = 'active';
