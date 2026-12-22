package security

import (
	"testing"
	"time"
)

func TestIPAllowed(t *testing.T) {
	l := []string{"10.0.0.0/8", "203.0.113.7", "2001:db8::/32"}
	for ip, want := range map[string]bool{
		"10.1.2.3": true, "11.0.0.1": false, "203.0.113.7": true, "203.0.113.8": false,
		"2001:db8::1": true, "::ffff:10.0.0.1": true,
	} {
		if IPAllowed(ip, l) != want {
			t.Errorf("%s: want %v", ip, want)
		}
	}
	if !IPAllowed("1.2.3.4", nil) {
		t.Error("empty list must allow")
	}
}

func TestLimiter(t *testing.T) {
	l := NewLimiter()
	for i := 0; i < 3; i++ {
		if !l.Allow("k", 3, time.Minute) {
			t.Fatal("should allow")
		}
	}
	if l.Allow("k", 3, time.Minute) {
		t.Fatal("should block")
	}
}
