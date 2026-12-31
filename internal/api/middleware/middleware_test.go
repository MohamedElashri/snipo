package middleware

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
)

func TestRequestID(t *testing.T) {
	handler := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Check that request ID is in context
		requestID := GetRequestID(r.Context())
		if requestID == "" {
			t.Error("expected request ID in context, got empty string")
		}

		// Check that it looks like a UUID
		if len(requestID) != 36 || strings.Count(requestID, "-") != 4 {
			t.Errorf("request ID doesn't look like UUID: %s", requestID)
		}

		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/test", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	// Check that X-Request-ID header is set
	requestID := rr.Header().Get("X-Request-ID")
	if requestID == "" {
		t.Error("expected X-Request-ID header")
	}

	// Verify it's a valid UUID format
	if len(requestID) != 36 {
		t.Errorf("expected UUID format (36 chars), got %d: %s", len(requestID), requestID)
	}
}

func TestRequestID_PreExisting(t *testing.T) {
	// Test that existing request IDs are preserved
	existingID := "existing-request-id-12345"

	handler := RequestID(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestID := GetRequestID(r.Context())
		if requestID != existingID {
			t.Errorf("expected request ID %s, got %s", existingID, requestID)
		}
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/test", nil)
	req.Header.Set("X-Request-ID", existingID)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	// Check that the existing ID is in the response
	if rr.Header().Get("X-Request-ID") != existingID {
		t.Errorf("expected X-Request-ID: %s, got %s", existingID, rr.Header().Get("X-Request-ID"))
	}
}

func TestGetRequestID(t *testing.T) {
	// Test with request ID in context
	ctx := context.WithValue(context.Background(), ContextKeyRequestID, "test-id-123")
	requestID := GetRequestID(ctx)
	if requestID != "test-id-123" {
		t.Errorf("expected 'test-id-123', got '%s'", requestID)
	}

	// Test with no request ID
	emptyCtx := context.Background()
	requestID = GetRequestID(emptyCtx)
	if requestID != "" {
		t.Errorf("expected empty string, got '%s'", requestID)
	}
}

func TestLogger(t *testing.T) {
	tests := []struct {
		name     string
		level    slog.Level
		status   int
		loggedAt string
	}{
		{name: "success", status: http.StatusOK},
		{name: "redirect", status: http.StatusSeeOther},
		{name: "client error", status: http.StatusNotFound},
		{name: "server error", status: http.StatusInternalServerError, loggedAt: "ERROR"},
		{name: "debug success", level: slog.LevelDebug, status: http.StatusOK, loggedAt: "DEBUG"},
		{name: "debug client error", level: slog.LevelDebug, status: http.StatusNotFound, loggedAt: "DEBUG"},
		{name: "debug server error", level: slog.LevelDebug, status: http.StatusServiceUnavailable, loggedAt: "ERROR"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var logs bytes.Buffer
			logger := slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: tt.level}))
			handler := RequestID(Logger(logger)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
			})))
			req := httptest.NewRequest(http.MethodGet, "/test", nil)
			req.Header.Set("X-Request-ID", "test-request")
			resp := httptest.NewRecorder()
			handler.ServeHTTP(resp, req)
			if resp.Code != tt.status {
				t.Errorf("response status = %d, want %d", resp.Code, tt.status)
			}
			if tt.loggedAt == "" {
				if logs.Len() != 0 {
					t.Errorf("expected no request log, got %q", logs.String())
				}
				return
			}
			for _, field := range []string{"level=" + tt.loggedAt, "msg=request", "request_id=test-request", "method=GET", "status=" + strconv.Itoa(tt.status), "duration="} {
				if !strings.Contains(logs.String(), field) {
					t.Errorf("expected field %q in %q", field, logs.String())
				}
			}
		})
	}
}

func TestSecurityHeaders_API(t *testing.T) {
	handler := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/api/v1/snippets", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	// Check API-specific headers
	if version := rr.Header().Get("X-API-Version"); version != APIVersion {
		t.Errorf("expected X-API-Version: %s, got %s", APIVersion, version)
	}

	// Check CSP for API routes (should be stricter)
	csp := rr.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'none'") {
		t.Errorf("expected strict CSP for API routes, got: %s", csp)
	}

	// Check other security headers
	headers := map[string]string{
		"X-Content-Type-Options":    "nosniff",
		"X-Frame-Options":           "DENY",
		"Strict-Transport-Security": "max-age=31536000; includeSubDomains",
		"Referrer-Policy":           "strict-origin-when-cross-origin",
	}

	for header, expected := range headers {
		if val := rr.Header().Get(header); !strings.Contains(val, expected) {
			t.Errorf("expected %s to contain '%s', got '%s'", header, expected, val)
		}
	}
	if val := rr.Header().Get("X-XSS-Protection"); val != "" {
		t.Errorf("expected deprecated X-XSS-Protection header to be omitted, got %q", val)
	}
}

func TestSecurityHeaders_Web(t *testing.T) {
	handler := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	// Web routes should NOT have X-API-Version
	if version := rr.Header().Get("X-API-Version"); version != "" {
		t.Errorf("expected no X-API-Version for web routes, got %s", version)
	}

	// Check CSP for web routes (should allow scripts, styles, etc.)
	csp := rr.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "default-src 'self'") {
		t.Errorf("expected permissive CSP for web routes, got: %s", csp)
	}
	directives := make(map[string]string)
	for _, part := range strings.Split(csp, ";") {
		part = strings.TrimSpace(part)
		if name, value, ok := strings.Cut(part, " "); ok {
			directives[name] = value
		}
	}
	scriptSrc := directives["script-src"]
	if scriptSrc != "'self'" {
		t.Errorf("expected script-src %q, got %q", "'self'", scriptSrc)
	}
	if strings.Contains(scriptSrc, "'unsafe-inline'") || strings.Contains(scriptSrc, "'unsafe-eval'") || strings.Contains(scriptSrc, "blob:") {
		t.Errorf("script-src must not allow unsafe-inline, unsafe-eval, or blob:, got %q", scriptSrc)
	}
	if directives["worker-src"] != "'self' blob:" {
		t.Errorf("expected worker-src %q, got %q", "'self' blob:", directives["worker-src"])
	}
	if directives["object-src"] != "'none'" {
		t.Errorf("expected object-src %q, got %q", "'none'", directives["object-src"])
	}
	if val := rr.Header().Get("X-XSS-Protection"); val != "" {
		t.Errorf("expected deprecated X-XSS-Protection header to be omitted, got %q", val)
	}
}

func TestSecurityHeaders_Permissions(t *testing.T) {
	handler := SecurityHeaders(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))

	req := httptest.NewRequest("GET", "/", nil)
	rr := httptest.NewRecorder()
	handler.ServeHTTP(rr, req)

	// Check Permissions-Policy header
	if pp := rr.Header().Get("Permissions-Policy"); pp == "" {
		t.Error("expected Permissions-Policy header")
	} else if !strings.Contains(pp, "camera=()") {
		t.Errorf("expected camera restriction in Permissions-Policy, got: %s", pp)
	}
}

func TestResponseWriter(t *testing.T) {
	// Test that our wrapped response writer captures status codes
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		wrapped, ok := w.(*responseWriter)
		if !ok {
			t.Fatal("expected responseWriter type")
		}

		// Default should be 200
		if wrapped.statusCode != http.StatusOK {
			t.Errorf("expected default status 200, got %d", wrapped.statusCode)
		}

		w.WriteHeader(http.StatusCreated)

		// After WriteHeader, should be 201
		if wrapped.statusCode != http.StatusCreated {
			t.Errorf("expected status 201, got %d", wrapped.statusCode)
		}
	})

	req := httptest.NewRequest("GET", "/test", nil)

	// Wrap with our responseWriter
	rr := httptest.NewRecorder()
	wrapped := &responseWriter{ResponseWriter: rr, statusCode: http.StatusOK}

	handler.ServeHTTP(wrapped, req)

	if wrapped.statusCode != http.StatusCreated {
		t.Errorf("expected final status 201, got %d", wrapped.statusCode)
	}
}

func TestResponseWriterPreservesFirstFinalStatus(t *testing.T) {
	t.Run("explicit", func(t *testing.T) {
		w := &responseWriter{ResponseWriter: httptest.NewRecorder(), statusCode: http.StatusOK}
		w.WriteHeader(http.StatusCreated)
		w.WriteHeader(http.StatusInternalServerError)
		if w.statusCode != http.StatusCreated {
			t.Errorf("recorded status = %d, want 201", w.statusCode)
		}
	})
	t.Run("implicit", func(t *testing.T) {
		w := &responseWriter{ResponseWriter: httptest.NewRecorder(), statusCode: http.StatusOK}
		if _, err := w.Write([]byte("ok")); err != nil {
			t.Fatal(err)
		}
		w.WriteHeader(http.StatusInternalServerError)
		if w.statusCode != http.StatusOK {
			t.Errorf("recorded status = %d, want 200", w.statusCode)
		}
	})
}

func TestGetClientIP(t *testing.T) {
	tests := []struct {
		name       string
		remoteAddr string
		xff        string
		xri        string
		trustProxy bool
		expected   string
	}{
		{
			name:       "direct connection",
			remoteAddr: "192.168.1.100:12345",
			trustProxy: false,
			expected:   "192.168.1.100",
		},
		{
			name:       "xff with trust",
			remoteAddr: "10.0.0.1:12345",
			xff:        "203.0.113.1, 198.51.100.1",
			trustProxy: true,
			expected:   "198.51.100.1",
		},
		{
			name:       "xff without trust",
			remoteAddr: "192.168.1.100:12345",
			xff:        "203.0.113.1",
			trustProxy: false,
			expected:   "192.168.1.100",
		},
		{
			name:       "x-real-ip with trust",
			remoteAddr: "10.0.0.1:12345",
			xri:        "203.0.113.5",
			trustProxy: true,
			expected:   "203.0.113.5",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Set trust proxy setting
			oldTrust := TrustProxy
			TrustProxy = tt.trustProxy
			defer func() { TrustProxy = oldTrust }()

			req := httptest.NewRequest("GET", "/test", nil)
			req.RemoteAddr = tt.remoteAddr
			if tt.xff != "" {
				req.Header.Set("X-Forwarded-For", tt.xff)
			}
			if tt.xri != "" {
				req.Header.Set("X-Real-IP", tt.xri)
			}

			ip := getClientIP(req)
			if ip != tt.expected {
				t.Errorf("expected IP %s, got %s", tt.expected, ip)
			}
		})
	}
}
