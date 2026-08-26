package providers

import "testing"

func TestPPCustomerMessage(t *testing.T) {
	cases := []struct{ in, want string }{
		{"PitchTZ booking PTZ-914579", "PitchTZ booking PTZ 91"},
		{"simple message", "simple message"},
		{"a-b", ""},                       // under 4 chars after cleaning
		{"!!!###", ""},                    // nothing left
		{"Malipo payment: order #42", "Malipo payment order 4"},
		{"", ""},
	}
	for _, c := range cases {
		if got := ppCustomerMessage(c.in); got != c.want {
			t.Errorf("ppCustomerMessage(%q) = %q, want %q", c.in, got, c.want)
		}
	}
}
