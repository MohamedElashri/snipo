package main

import (
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
)

func TestCheckHealth(t *testing.T) {
	tests := []struct {
		name     string
		basePath string
		pingPath string
		status   int
		want     int
	}{
		{name: "root", pingPath: "/ping", status: http.StatusOK},
		{name: "subpath", basePath: "/snipo/", pingPath: "/snipo/ping", status: http.StatusOK},
		{name: "unavailable", basePath: "/snipo", pingPath: "/snipo/ping", status: http.StatusServiceUnavailable, want: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != tt.pingPath {
					t.Errorf("health path = %q, want %q", r.URL.Path, tt.pingPath)
				}
				w.WriteHeader(tt.status)
			}))
			defer server.Close()
			t.Setenv("SNIPO_HOST", "0.0.0.0")
			t.Setenv("SNIPO_PORT", strconv.Itoa(server.Listener.Addr().(*net.TCPAddr).Port))
			t.Setenv("SNIPO_BASE_PATH", tt.basePath)
			if got := checkHealth(); got != tt.want {
				t.Errorf("health exit code = %d, want %d", got, tt.want)
			}
		})
	}
}
