package middleware

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/MohamedElashri/snipo/pkg/models"
)

func TestAPIRateLimiter_Basic(t *testing.T) {
	config := RateLimitConfig{
		ReadLimit:  5, // 5 requests
		WriteLimit: 3,
		AdminLimit: 2,
		Window:     time.Second,
	}

	rl := NewAPIRateLimiter(config)

	testHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})

	// Test read limit
	t.Run("read_limit", func(t *testing.T) {
		handler := rl.RateLimitByPermission(PermissionRead)(testHandler)

		// Make requests up to limit
		for i := 0; i < 5; i++ {
			req := httptest.NewRequest("GET", "/test", nil)
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)

			if rr.Code != http.StatusOK {
				t.Errorf("request %d: expected 200, got %d", i+1, rr.Code)
			}

			// Check rate limit headers
			if limit := rr.Header().Get("X-RateLimit-Limit"); limit != "5" {
				t.Errorf("expected X-RateLimit-Limit: 5, got %s", limit)
			}
		}

		// Next request should be rate limited
		req := httptest.NewRequest("GET", "/test", nil)
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)

		if rr.Code != http.StatusTooManyRequests {
			t.Errorf("expected 429, got %d", rr.Code)
		}

		if retryAfter := rr.Header().Get("Retry-After"); retryAfter == "" {
			t.Error("expected Retry-After header")
		}
	})
}

func TestAPIRateLimiter_PerToken(t *testing.T) {
	config := RateLimitConfig{
		ReadLimit: 3,
		Window:    time.Second,
	}

	rl := NewAPIRateLimiter(config)
	handler := rl.RateLimitByPermission(PermissionRead)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Create two different tokens
	token1 := &models.APIToken{ID: 1, Name: "token1", Permissions: PermissionRead}
	token2 := &models.APIToken{ID: 2, Name: "token2", Permissions: PermissionRead}

	// Each token should have its own limit
	for i := 0; i < 3; i++ {
		// Token 1
		req1 := httptest.NewRequest("GET", "/test", nil)
		ctx1 := context.WithValue(req1.Context(), ContextKeyAPIToken, token1)
		req1 = req1.WithContext(ctx1)
		rr1 := httptest.NewRecorder()
		handler.ServeHTTP(rr1, req1)

		if rr1.Code != http.StatusOK {
			t.Errorf("token1 request %d: expected 200, got %d", i+1, rr1.Code)
		}

		// Token 2
		req2 := httptest.NewRequest("GET", "/test", nil)
		ctx2 := context.WithValue(req2.Context(), ContextKeyAPIToken, token2)
		req2 = req2.WithContext(ctx2)
		rr2 := httptest.NewRecorder()
		handler.ServeHTTP(rr2, req2)

		if rr2.Code != http.StatusOK {
			t.Errorf("token2 request %d: expected 200, got %d", i+1, rr2.Code)
		}
	}

	// Next request for token1 should be limited
	req1 := httptest.NewRequest("GET", "/test", nil)
	ctx1 := context.WithValue(req1.Context(), ContextKeyAPIToken, token1)
	req1 = req1.WithContext(ctx1)
	rr1 := httptest.NewRecorder()
	handler.ServeHTTP(rr1, req1)

	if rr1.Code != http.StatusTooManyRequests {
		t.Errorf("expected 429 for token1, got %d", rr1.Code)
	}

	// But token2 should also be limited (both used up their 3 requests)
	req2 := httptest.NewRequest("GET", "/test", nil)
	ctx2 := context.WithValue(req2.Context(), ContextKeyAPIToken, token2)
	req2 = req2.WithContext(ctx2)
	rr2 := httptest.NewRecorder()
	handler.ServeHTTP(rr2, req2)

	if rr2.Code != http.StatusTooManyRequests {
		t.Errorf("expected 429 for token2, got %d", rr2.Code)
	}
}

func TestAPIRateLimiter_Headers(t *testing.T) {
	config := RateLimitConfig{
		ReadLimit: 10,
		Window:    time.Hour,
	}

	rl := NewAPIRateLimiter(config)
	handler := rl.RateLimitByPermission(PermissionRead)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/test", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	// Check headers
	headers := []string{"X-RateLimit-Limit", "X-RateLimit-Remaining", "X-RateLimit-Reset"}
	for _, h := range headers {
		if val := rr.Header().Get(h); val == "" {
			t.Errorf("expected %s header to be set", h)
		}
	}

	// Check specific values
	if limit := rr.Header().Get("X-RateLimit-Limit"); limit != "10" {
		t.Errorf("expected limit 10, got %s", limit)
	}

	remaining, _ := strconv.Atoi(rr.Header().Get("X-RateLimit-Remaining"))
	if remaining != 9 { // 10 - 1 request
		t.Errorf("expected remaining 9, got %d", remaining)
	}
}

func TestAPIRateLimiter_DifferentPermissions(t *testing.T) {
	config := RateLimitConfig{
		ReadLimit:  10,
		WriteLimit: 5,
		AdminLimit: 2,
		Window:     time.Second,
	}

	rl := NewAPIRateLimiter(config)

	tests := []struct {
		permission string
		limit      int
	}{
		{PermissionRead, 10},
		{PermissionWrite, 5},
		{PermissionAdmin, 2},
	}

	for _, tt := range tests {
		t.Run(tt.permission, func(t *testing.T) {
			handler := rl.RateLimitByPermission(tt.permission)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(http.StatusOK)
			}))

			// Use unique identifier for each test
			token := &models.APIToken{
				ID:          int64(time.Now().UnixNano()),
				Name:        fmt.Sprintf("test-%s", tt.permission),
				Permissions: tt.permission,
			}

			// Make requests up to limit
			for i := 0; i < tt.limit; i++ {
				req := httptest.NewRequest("GET", "/test", nil)
				ctx := context.WithValue(req.Context(), ContextKeyAPIToken, token)
				req = req.WithContext(ctx)
				rr := httptest.NewRecorder()
				handler.ServeHTTP(rr, req)

				if rr.Code != http.StatusOK {
					t.Errorf("request %d: expected 200, got %d", i+1, rr.Code)
				}
			}

			// Next request should fail
			req := httptest.NewRequest("GET", "/test", nil)
			ctx := context.WithValue(req.Context(), ContextKeyAPIToken, token)
			req = req.WithContext(ctx)
			rr := httptest.NewRecorder()
			handler.ServeHTTP(rr, req)

			if rr.Code != http.StatusTooManyRequests {
				t.Errorf("expected 429, got %d", rr.Code)
			}
		})
	}
}

func TestAPIRateLimiter_ConvenienceFunctions(t *testing.T) {
	config := RateLimitConfig{
		ReadLimit:  10,
		WriteLimit: 5,
		AdminLimit: 2,
		Window:     time.Second,
	}

	rl := NewAPIRateLimiter(config)

	tests := []struct {
		name     string
		handler  http.Handler
		expected string
	}{
		{"RateLimitRead", rl.RateLimitRead(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})), "10"},
		{"RateLimitWrite", rl.RateLimitWrite(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})), "5"},
		{"RateLimitAdmin", rl.RateLimitAdmin(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusOK)
		})), "2"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			req := httptest.NewRequest("GET", "/test", nil)
			rr := httptest.NewRecorder()
			tt.handler.ServeHTTP(rr, req)

			if limit := rr.Header().Get("X-RateLimit-Limit"); limit != tt.expected {
				t.Errorf("expected limit %s, got %s", tt.expected, limit)
			}
		})
	}
}

func TestAPIRateLimiter_DefaultConfig(t *testing.T) {
	// Test that zero values get set to defaults
	rl := NewAPIRateLimiter(RateLimitConfig{})

	if rl.readLimit != 1000 {
		t.Errorf("expected default readLimit 1000, got %d", rl.readLimit)
	}
	if rl.writeLimit != 500 {
		t.Errorf("expected default writeLimit 500, got %d", rl.writeLimit)
	}
	if rl.adminLimit != 100 {
		t.Errorf("expected default adminLimit 100, got %d", rl.adminLimit)
	}
	if rl.window != time.Hour {
		t.Errorf("expected default window 1h, got %v", rl.window)
	}
}

func TestAPIRateLimiter_BucketsScopedByPermission(t *testing.T) {
	rl := NewAPIRateLimiter(RateLimitConfig{
		ReadLimit:  2,
		WriteLimit: 2,
		AdminLimit: 1,
		Window:     time.Minute,
	})
	ok := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	})
	token := &models.APIToken{ID: 42, Name: "admin-token", Permissions: PermissionAdmin}
	readHandler := rl.RateLimitRead(ok)
	adminHandler := rl.RateLimitAdmin(ok)

	// Exhaust read bucket for the same token.
	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req = req.WithContext(context.WithValue(req.Context(), ContextKeyAPIToken, token))
		rr := httptest.NewRecorder()
		readHandler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("read request %d: expected 200, got %d", i+1, rr.Code)
		}
	}

	// Admin bucket must remain independent of read traffic.
	req := httptest.NewRequest(http.MethodPost, "/admin", nil)
	req = req.WithContext(context.WithValue(req.Context(), ContextKeyAPIToken, token))
	rr := httptest.NewRecorder()
	adminHandler.ServeHTTP(rr, req)
	if rr.Code != http.StatusOK {
		t.Fatalf("admin request after exhausting read: expected 200, got %d", rr.Code)
	}

	// Next admin request should hit the admin limit.
	req2 := httptest.NewRequest(http.MethodPost, "/admin", nil)
	req2 = req2.WithContext(context.WithValue(req2.Context(), ContextKeyAPIToken, token))
	rr2 := httptest.NewRecorder()
	adminHandler.ServeHTTP(rr2, req2)
	if rr2.Code != http.StatusTooManyRequests {
		t.Fatalf("second admin request: expected 429, got %d", rr2.Code)
	}
}

func TestAPIRateLimiter_AnonymousTokenUsesClientIP(t *testing.T) {
	rl := NewAPIRateLimiter(RateLimitConfig{
		ReadLimit: 1,
		Window:    time.Minute,
	})
	handler := rl.RateLimitRead(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	anonToken := &models.APIToken{ID: 0, Name: "anonymous-disable-login", Permissions: PermissionWrite}

	makeReq := func(remoteAddr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.RemoteAddr = remoteAddr
		req = req.WithContext(context.WithValue(req.Context(), ContextKeyAPIToken, anonToken))
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	if rr := makeReq("198.51.100.10:1234"); rr.Code != http.StatusOK {
		t.Fatalf("first client first request: expected 200, got %d", rr.Code)
	}
	if rr := makeReq("198.51.100.10:5678"); rr.Code != http.StatusTooManyRequests {
		t.Fatalf("first client second request: expected 429, got %d", rr.Code)
	}
	if rr := makeReq("198.51.100.20:1234"); rr.Code != http.StatusOK {
		t.Fatalf("second client first request: expected 200, got %d", rr.Code)
	}
}

func TestAPIRateLimiter_BoundsEntries(t *testing.T) {
	rl := NewAPIRateLimiter(RateLimitConfig{
		ReadLimit: 10,
		Window:    time.Minute,
	})
	rl.maxEntries = 3
	handler := rl.RateLimitRead(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	// Pre-populate an expired entry to verify expired entries are evicted first.
	rl.mu.Lock()
	rl.requests["ip:198.51.100.1:"+PermissionRead] = []time.Time{time.Now().Add(-2 * time.Minute)}
	rl.requests["ip:198.51.100.2:"+PermissionRead] = []time.Time{time.Now().Add(-30 * time.Second)}
	rl.requests["ip:198.51.100.3:"+PermissionRead] = []time.Time{time.Now().Add(-10 * time.Second)}
	rl.mu.Unlock()

	for _, ip := range []string{"198.51.100.4:1000", "198.51.100.5:1000"} {
		req := httptest.NewRequest(http.MethodGet, "/test", nil)
		req.RemoteAddr = ip
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		if rr.Code != http.StatusOK {
			t.Fatalf("request from %s: expected 200, got %d", ip, rr.Code)
		}
	}

	rl.mu.RLock()
	defer rl.mu.RUnlock()
	if len(rl.requests) > 3 {
		t.Fatalf("expected map bounded to 3 entries, got %d", len(rl.requests))
	}
	if _, ok := rl.requests["ip:198.51.100.1:"+PermissionRead]; ok {
		t.Fatal("expected expired entry to be evicted")
	}
	if _, ok := rl.requests["ip:198.51.100.2:"+PermissionRead]; ok {
		t.Fatal("expected oldest active entry to be evicted")
	}
	if _, ok := rl.requests["ip:198.51.100.5:"+PermissionRead]; !ok {
		t.Fatal("expected newest entry to remain")
	}
}

func TestRateLimiter_BoundsEntriesAndRetryAfter(t *testing.T) {
	rl := NewRateLimiter(1, 2*time.Minute)
	rl.maxEntries = 2
	handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	send := func(addr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, "/login", nil)
		req.RemoteAddr = addr
		rr := httptest.NewRecorder()
		handler.ServeHTTP(rr, req)
		return rr
	}

	if rr := send("203.0.113.1:1000"); rr.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", rr.Code)
	}
	rr := send("203.0.113.1:1000")
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rr.Code)
	}
	if got := rr.Header().Get("Retry-After"); got != "120" {
		t.Fatalf("expected Retry-After 120 for 2m window, got %q", got)
	}

	// Trigger capacity eviction across distinct IPs.
	rl.mu.Lock()
	rl.requests["203.0.113.1"] = []time.Time{time.Now().Add(-time.Minute)}
	rl.mu.Unlock()
	send("203.0.113.2:1000")
	send("203.0.113.3:1000")

	rl.mu.RLock()
	defer rl.mu.RUnlock()
	if len(rl.requests) > 2 {
		t.Fatalf("expected RateLimiter map bounded to 2 entries, got %d", len(rl.requests))
	}
	if _, ok := rl.requests["203.0.113.1"]; ok {
		t.Fatal("expected oldest IP to be evicted")
	}
	if _, ok := rl.requests["203.0.113.3"]; !ok {
		t.Fatal("expected newest IP to remain")
	}
}

func TestRateLimiter_RetryAfterSubSecondRoundsUp(t *testing.T) {
	rl := NewRateLimiter(1, 250*time.Millisecond)
	handler := rl.Middleware(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest(http.MethodPost, "/login", nil)
	req.RemoteAddr = "203.0.113.9:1000"
	handler.ServeHTTP(httptest.NewRecorder(), req)

	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)
	if rr.Code != http.StatusTooManyRequests {
		t.Fatalf("expected 429, got %d", rr.Code)
	}
	if got := rr.Header().Get("Retry-After"); got != "1" {
		t.Fatalf("expected Retry-After 1 for 250ms window, got %q", got)
	}
}
