package store

import "testing"

// 期望值来自 app.py 的 host_of（Python 3.11 urlsplit）。
func TestHostOf(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"https://GitHub.com/x", "github.com"},
		{"http://user:pw@Host:8080/x", "host"},
		{"//example.com/path", "example.com"},
		{"example.com", ""},
		{"file:///tmp/x", ""},
		{"http://[::1]:8180/", "::1"},
		{"", ""},
	}
	for _, tc := range cases {
		if got := HostOf(tc.raw); got != tc.want {
			t.Errorf("HostOf(%q) = %q，期望 %q", tc.raw, got, tc.want)
		}
	}
}
