package storage

import (
	"context"
	"fmt"
	"strings"
	"time"
)

// StayTimes returns the default check-in and checkout times (HH:MM) from Settings.
func StayTimes(ctx context.Context, db *DB) (checkin, checkout string) {
	checkin, checkout = "15:00", "11:00"
	var v string
	if db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'checkin_time'`).Scan(&v) == nil && validHHMM(v) {
		checkin = v
	}
	if db.QueryRowContext(ctx, `SELECT value FROM settings WHERE key = 'checkout_time'`).Scan(&v) == nil && validHHMM(v) {
		checkout = v
	}
	return checkin, checkout
}

func validHHMM(s string) bool {
	_, _, err := ParseHHMM(s)
	return err == nil
}

// ParseHHMM parses "HH:MM" (24-hour).
func ParseHHMM(s string) (int, int, error) {
	var h, m int
	if _, err := fmt.Sscanf(strings.TrimSpace(s), "%d:%d", &h, &m); err != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("time must be HH:MM (24-hour), got %q", s)
	}
	return h, m, nil
}

// At returns the local time on date (YYYY-MM-DD) at hhmm.
func At(date, hhmm string) (time.Time, error) {
	d, err := time.ParseInLocation("2006-01-02", date, time.Local)
	if err != nil {
		return time.Time{}, fmt.Errorf("bad date %q", date)
	}
	h, m, err := ParseHHMM(hhmm)
	if err != nil {
		return time.Time{}, err
	}
	return time.Date(d.Year(), d.Month(), d.Day(), h, m, 0, 0, time.Local), nil
}

// StayWindow computes when a guest's code works: the check-in date at the
// early check-in time (or the default), until the checkout date at the late
// checkout time (or the default).
func StayWindow(checkinDate, checkoutDate string, early, late *string, defIn, defOut string) (from, until time.Time, err error) {
	in, out := defIn, defOut
	if early != nil && *early != "" {
		in = *early
	}
	if late != nil && *late != "" {
		out = *late
	}
	if from, err = At(checkinDate, in); err != nil {
		return
	}
	if until, err = At(checkoutDate, out); err != nil {
		return
	}
	if !from.Before(until) {
		err = fmt.Errorf("the code would end before it starts")
	}
	return from, until, err
}
