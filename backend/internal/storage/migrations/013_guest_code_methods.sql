-- How each calendar makes guest codes: phone (check-in day + phone last 4),
-- dates (from the stay dates), confirmation (from the booking's confirmation
-- code), random.
ALTER TABLE calendar_subscriptions ADD COLUMN code_method TEXT NOT NULL DEFAULT 'phone';

-- Per booking: the method wanted, how the code was actually made (falls back
-- to random), why, and details read from the booking.
ALTER TABLE guest_pins ADD COLUMN code_method TEXT;
ALTER TABLE guest_pins ADD COLUMN code_source TEXT;
ALTER TABLE guest_pins ADD COLUMN code_note TEXT;
ALTER TABLE guest_pins ADD COLUMN confirmation_code TEXT;
ALTER TABLE guest_pins ADD COLUMN reservation_url TEXT;
ALTER TABLE guest_pins ADD COLUMN phone_last4 TEXT;
UPDATE guest_pins SET code_source = 'custom' WHERE generation_method = 'custom';
