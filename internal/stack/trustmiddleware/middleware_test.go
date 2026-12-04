package trustedip

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestForwardedIdentity(t *testing.T) {
	for _, tc := range []struct {
		name, peer, custom, xff, expected string
	}{
		{"ignore direct client's header", "192.0.2.10:421", "203.0.113.6", "203.0.113.7", "192.0.2.10"},
		{"trusted header preference", "198.51.100.20:421", "2001:db8::7", "203.0.113.7", "2001:db8::7"},
		{"trusted chain skips only trusted right edge", "198.51.100.20:421", "", "203.0.113.5, 203.0.113.7, 198.51.100.10", "203.0.113.7"},
		{"invalid last hop falls back to peer", "198.51.100.20:421", "invalid", "203.0.113.7, wrong", "198.51.100.20"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			next := http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				for _, header := range []string{"X-Forwarded-For", "X-Real-IP"} {
					if got := r.Header.Get(header); got != tc.expected {
						t.Errorf("%s = %q, want %q", header, got, tc.expected)
					}
				}
				for _, header := range []string{"X-Visitor-IP", "Forwarded", "CF-Connecting-IP", "X_Forwarded_For", "X-Real_IP"} {
					if r.Header.Get(header) != "" {
						t.Errorf("%s leaked upstream", header)
					}
				}
			})
			proxy, err := New(t.Context(), next, &Config{Addresses: []string{"198.51.100.0/24"}, Headers: []string{"X-Visitor-IP", "X-Forwarded-For"}}, "ship")
			if err != nil {
				t.Fatal(err)
			}
			request := httptest.NewRequest(http.MethodGet, "/", nil)
			request.RemoteAddr = tc.peer
			request.Header.Set("X-Visitor-IP", tc.custom)
			request.Header.Set("X-Forwarded-For", tc.xff)
			request.Header.Set("Forwarded", "for=203.0.113.6")
			request.Header.Set("CF-Connecting-IP", "203.0.113.6")
			request.Header.Set("X_Forwarded_For", "203.0.113.6")
			request.Header.Set("X-Real_IP", "203.0.113.6")
			proxy.ServeHTTP(httptest.NewRecorder(), request)
		})
	}
}
