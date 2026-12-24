package calendar

import (
	"testing"
	"time"
)

func TestParseBookingInfo(t *testing.T) {
	desc := "Reservation URL: https://www.airbnb.com/hosting/reservations/details/HMABCDE123\nPhone Number (Last 4 Digits): 4321"
	b := ParseBookingInfo(desc)
	if b.Confirmation != "HMABCDE123" || b.PhoneLast4 != "4321" || b.URL != "https://www.airbnb.com/hosting/reservations/details/HMABCDE123" {
		t.Errorf("got %+v", b)
	}
	if b := ParseBookingInfo(""); b != (BookingInfo{}) {
		t.Errorf("empty description: %+v", b)
	}
}

func TestCodeMethods(t *testing.T) {
	in := time.Date(2026, 12, 24, 15, 0, 0, 0, time.Local)
	out := time.Date(2026, 12, 27, 11, 0, 0, 0, time.Local)
	info := BookingInfo{Confirmation: "HMABCDE123", PhoneLast4: "4321"}
	cases := []struct {
		method string
		n      int
		want   string
	}{
		{CodeMethodPhone, 4, "4321"},
		{CodeMethodPhone, 6, "244321"},
		{CodeMethodPhone, 8, "12244321"},
		{CodeMethodPhoneLast4, 4, "4321"},
		{CodeMethodPhoneLast4, 6, "4321"},
		{CodeMethodPhoneLast4, 8, "4321"},
		{CodeMethodDates, 4, "2427"},
		{CodeMethodDates, 6, "122427"},
		{CodeMethodDates, 8, "12241227"},
	}
	for _, c := range cases {
		if got, ok, why := codeByMethod(c.method, in, out, info, c.n); !ok || got != c.want {
			t.Errorf("%s/%d = %q (%v %s), want %q", c.method, c.n, got, ok, why, c.want)
		}
	}
	a, ok, _ := codeByMethod(CodeMethodConfirmation, in, out, info, 6)
	b, _, _ := codeByMethod(CodeMethodConfirmation, in, out, info, 6)
	if !ok || len(a) != 6 || a != b || a[0] == '0' {
		t.Errorf("confirmation code %q/%q: want stable 6 digits", a, b)
	}
	if _, ok, why := codeByMethod(CodeMethodPhone, in, out, BookingInfo{}, 6); ok || why == "" {
		t.Error("phone method without a phone should fail with a reason")
	}
	if _, ok, why := codeByMethod(CodeMethodPhoneLast4, in, out, BookingInfo{}, 6); ok || why == "" {
		t.Error("phone last 4 method without a phone should fail with a reason")
	}
}
