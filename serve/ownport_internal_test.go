package serve

import (
	"context"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
)

// A page names the port a person reached the server on: the Host's, not the connection's inside a container; the connection's only when the Host names none.
func TestOwnPort(t *testing.T) {
	inside := &net.TCPAddr{IP: net.ParseIP("172.17.0.2"), Port: 8080}
	for _, tt := range []struct {
		name, host string
		local      net.Addr
		want       string
	}{
		{"host port wins over the connection's", "localhost:9090", inside, "9090"},
		{"host port alone", "localhost:9090", nil, "9090"},
		{"connection's port when the host names none", "localhost", inside, "8080"},
		{"neither", "localhost", nil, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/", nil)
			r.Host = tt.host
			if tt.local != nil {
				r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, tt.local))
			}
			if got := ownPort(r); got != tt.want {
				t.Fatalf("ownPort = %q, want %q", got, tt.want)
			}
		})
	}
}
