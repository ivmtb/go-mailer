package web

import "testing"

func TestOriginAllowed(t *testing.T) {
	list := []string{"https://acme.com", "shop.example.org", "*.acme.io"}
	cases := map[string]bool{
		"https://acme.com":         true,
		"http://acme.com":          false,
		"https://evil.com":         false,
		"https://acme.com.evil.io": false,
		"http://shop.example.org":  true,
		"https://a.b.acme.io":      true,
		"https://acme.io":          false,
		"https://evilacme.io":      false,
	}
	for o, want := range cases {
		if got := originAllowed(o, list); got != want {
			t.Errorf("%s: got %v want %v", o, got, want)
		}
	}
}
