package calendar

import (
	"crypto/sha256"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"

	"github.com/guest-lock-manager/backend/internal/pin"
	"github.com/guest-lock-manager/backend/internal/storage/models"
)

// Code methods a calendar can use for its guests' codes.
const (
	CodeMethodPhone        = "phone"        // check-in day + phone last 4, to the code length
	CodeMethodPhoneLast4   = "phone4"       // phone last 4 only, whatever the code length
	CodeMethodDates        = "dates"        // from the stay dates
	CodeMethodConfirmation = "confirmation" // digits derived from the confirmation code
	CodeMethodRandom       = "random"
	CodeSourceCustom       = "custom" // set by the owner (Set code / New code)
)

// ValidCodeMethod reports whether m is a calendar code method.
func ValidCodeMethod(m string) bool {
	switch m {
	case CodeMethodPhone, CodeMethodPhoneLast4, CodeMethodDates, CodeMethodConfirmation, CodeMethodRandom:
		return true
	}
	return false
}

// BookingInfo is what a booking's description tells us.
type BookingInfo struct {
	Confirmation string // e.g. Airbnb's HM... code
	URL          string // link to the reservation
	PhoneLast4   string
}

var (
	reURL   = regexp.MustCompile(`(?i)reservation url:\s*(https?://\S+)`)
	reConf  = regexp.MustCompile(`/details/([A-Za-z0-9]+)`)
	rePhone = regexp.MustCompile(`(?i)last 4 digits\)?:\s*(\d{4})`)
)

// ParseBookingInfo reads the reservation link, confirmation code and phone
// last 4 from a booking description (Airbnb's format).
func ParseBookingInfo(desc string) BookingInfo {
	var b BookingInfo
	if m := reURL.FindStringSubmatch(desc); m != nil {
		b.URL = strings.TrimRight(m[1], ".,;)")
		if c := reConf.FindStringSubmatch(b.URL); c != nil {
			b.Confirmation = c[1]
		}
	}
	if m := rePhone.FindStringSubmatch(desc); m != nil {
		b.PhoneLast4 = m[1]
	}
	return b
}

// codeByMethod makes a code of n digits for a booking. ok is false (with
// why) when the method can't produce one for this booking.
func codeByMethod(method string, checkin, checkout time.Time, info BookingInfo, n int) (code string, ok bool, why string) {
	in, out := checkin.In(time.Local), checkout.In(time.Local)
	switch method {
	case CodeMethodPhone:
		if info.PhoneLast4 == "" {
			return "", false, "the booking has no phone number"
		}
		if n < 4 {
			return "", false, "codes are shorter than 4 digits"
		}
		// Filled with the check-in day (then month): 6 digits -> DD + last 4.
		prefix := fmt.Sprintf("%02d%02d", int(in.Month()), in.Day())
		return prefix[len(prefix)-(n-4):] + info.PhoneLast4, true, ""
	case CodeMethodPhoneLast4:
		// Always 4 digits, for locks that accept codes shorter than their
		// longest (e.g. 6-digit slots that take 4-8 digits). A lock that
		// enforces an exact length refuses it when the code is written.
		if info.PhoneLast4 == "" {
			return "", false, "the booking has no phone number"
		}
		return info.PhoneLast4, true, ""
	case CodeMethodDates:
		// 4: DDin DDout; 6: MM DDin DDout; 8: MMDDin MMDDout.
		s := fmt.Sprintf("%02d%02d%02d%02d", int(in.Month()), in.Day(), int(out.Month()), out.Day())
		switch {
		case n == 4:
			return s[2:4] + s[6:8], true, ""
		case n == 6:
			return s[0:4] + s[6:8], true, ""
		case n == 8:
			return s, true, ""
		case n == 5:
			return s[1:4] + s[6:8], true, ""
		case n == 7:
			return s[0:4] + s[5:8], true, ""
		}
		return "", false, fmt.Sprintf("dates can't make a %d-digit code", n)
	case CodeMethodConfirmation:
		if info.Confirmation == "" {
			return "", false, "the booking has no confirmation code"
		}
		h := sha256.Sum256([]byte(strings.ToUpper(info.Confirmation)))
		v := new(big.Int).SetBytes(h[:])
		mod := new(big.Int).Exp(big.NewInt(10), big.NewInt(int64(n-1)), nil)
		// First digit 1-9, the rest from the hash.
		first := int(h[0])%9 + 1
		return fmt.Sprintf("%d%0*s", first, n-1, new(big.Int).Mod(v, mod).String()), true, ""
	case CodeMethodRandom:
		return pin.RandomDigits(n), true, ""
	}
	return "", false, "unknown method " + method
}

// legacyMethod maps a code method to the guest_pins.generation_method value
// (kept for the table's CHECK constraint).
func legacyMethod(source string) string {
	switch source {
	case CodeMethodPhone, CodeMethodPhoneLast4:
		return models.GenerationMethodPhoneLast4
	case CodeMethodDates:
		return models.GenerationMethodDateBased
	case CodeSourceCustom:
		return models.GenerationMethodCustom
	}
	return models.GenerationMethodDescriptionRandom
}

// MethodLabel describes a code method for people.
func MethodLabel(m string) string {
	switch m {
	case CodeMethodPhone:
		return "check-in day + phone last 4"
	case CodeMethodPhoneLast4:
		return "phone last 4"
	case CodeMethodDates:
		return "stay dates"
	case CodeMethodConfirmation:
		return "from the confirmation code"
	case CodeMethodRandom:
		return "random"
	case CodeSourceCustom:
		return "set by you"
	}
	return m
}
