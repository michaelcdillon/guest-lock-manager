package calendar

import (
	"strings"
	"testing"
	"time"

	"github.com/guest-lock-manager/backend/internal/storage"
)

const sampleICS = `BEGIN:VCALENDAR
BEGIN:VEVENT
DTSTART;VALUE=DATE:20261220
DTEND;VALUE=DATE:20261223
UID:abc@airbnb.com
SUMMARY:Reserved
DESCRIPTION:Reservation URL: https://example.invalid\n
 Phone Number (Last 4 Digits): 1234
END:VEVENT
BEGIN:VEVENT
DTSTART;TZID=America/New_York:20261224T150000
DTEND:20261226T160000Z
UID:tz@example
SUMMARY:With times
END:VEVENT
END:VCALENDAR
`

func TestAllDayDatesAreLocal(t *testing.T) {
	old := time.Local
	time.Local = time.FixedZone("MST", -7*3600)
	defer func() { time.Local = old }()

	events, err := NewParser().Parse(strings.NewReader(sampleICS))
	if err != nil || len(events) != 2 {
		t.Fatalf("parse: %v, %d events", err, len(events))
	}
	e := events[0]
	if got := localDate(e.Start); got != "2026-12-20" {
		t.Errorf("check-in date = %s, want 2026-12-20", got)
	}
	if got := localDate(e.End); got != "2026-12-23" {
		t.Errorf("checkout date = %s, want 2026-12-23", got)
	}
	from, until, err := storage.StayWindow(localDate(e.Start), localDate(e.End), nil, nil, "15:00", "11:00")
	if err != nil {
		t.Fatal(err)
	}
	if from.Hour() != 15 || from.Location() != time.Local || until.Hour() != 11 || until.Day() != 23 {
		t.Errorf("window %v - %v, want 15:00 local on the 20th to 11:00 local on the 23rd", from, until)
	}
	if from.UTC().Hour() != 22 {
		t.Errorf("15:00 MST should be 22:00 UTC, got %v", from.UTC())
	}

	// TZID times are read in that zone; Z times in UTC.
	if got := events[1].Start.UTC().Format("15:04"); got != "20:00" {
		t.Errorf("TZID start = %s UTC, want 20:00", got)
	}
	if got := events[1].End.UTC().Format("15:04"); got != "16:00" {
		t.Errorf("Z end = %s UTC, want 16:00", got)
	}
}

func TestStayWindowOverrides(t *testing.T) {
	early, late := "12:00", "13:30"
	from, until, err := storage.StayWindow("2026-12-20", "2026-12-23", &early, &late, "15:00", "11:00")
	if err != nil {
		t.Fatal(err)
	}
	if from.Format("15:04") != "12:00" || until.Format("15:04") != "13:30" {
		t.Errorf("got %s - %s", from.Format("15:04"), until.Format("15:04"))
	}
	bad := "25:00"
	if _, _, err := storage.StayWindow("2026-12-20", "2026-12-23", &bad, nil, "15:00", "11:00"); err == nil {
		t.Error("25:00 accepted")
	}
	// Same-day stay where checkout comes before check-in.
	if _, _, err := storage.StayWindow("2026-12-20", "2026-12-20", nil, nil, "15:00", "11:00"); err == nil {
		t.Error("window ending before it starts accepted")
	}
}
