package lock

import "testing"

func TestIsBatteryMaintenance(t *testing.T) {
	cases := []struct {
		label, text string
		want        bool
	}{
		{"Battery maintenance status", "Replace battery soon", true},
		{"Battery maintenance status", "Replace battery now", true},
		{"Power Management", "Replace battery now", true},
		{"Lock state", "Lock jammed", false},
		{"Access Control", "Keypad temporary disabled", false},
	}
	for _, c := range cases {
		if got := isBatteryMaintenance(notifValue{label: c.label}, c.text); got != c.want {
			t.Errorf("isBatteryMaintenance(%q, %q) = %v, want %v", c.label, c.text, got, c.want)
		}
	}
}
