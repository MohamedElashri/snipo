package middleware

import (
	"context"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/MohamedElashri/snipo/internal/auth"
	"github.com/MohamedElashri/snipo/internal/repository"
	"github.com/MohamedElashri/snipo/internal/utils"
	"github.com/MohamedElashri/snipo/pkg/models"
)

// Context keys for authentication and request tracking
type contextKey string

const (
	// ContextKeyAPIToken is the context key for API token
	ContextKeyAPIToken contextKey = "api_token"
	// ContextKeyRequestID is the context key for request ID
	ContextKeyRequestID contextKey = "request_id"
	// ContextKeyAnonymousAccess marks requests allowed by the disable-login setting.
	ContextKeyAnonymousAccess contextKey = "anonymous_access"
)

// API version
const APIVersion = "1.0"

// RequestID generates a unique request ID for tracking
func RequestID(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Check if request already has an ID (from proxy/load balancer)
		requestID := r.Header.Get("X-Request-ID")
		if requestID == "" {
			// Generate new UUID
			requestID = utils.GenerateUUID()
		}

		// Add to response header
		w.Header().Set("X-Request-ID", requestID)

		// Add to context for use in handlers and logging
		ctx := context.WithValue(r.Context(), ContextKeyRequestID, requestID)

		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// GetRequestID retrieves the request ID from context
func GetRequestID(ctx context.Context) string {
	if requestID, ok := ctx.Value(ContextKeyRequestID).(string); ok {
		return requestID
	}
	return ""
}

// SecurityHeaders adds essential security headers to responses
func SecurityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Private pages/API responses must not be retained by shared HTTP caches.
		// StaticHandler overrides this for fingerprinted public assets.
		w.Header().Set("Cache-Control", "no-store")
		// API version header
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("X-API-Version", APIVersion)
		}

		// Prevent XSS
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("X-XSS-Protection", "1; mode=block")

		// Content Security Policy - differentiate between API and web routes
		if strings.HasPrefix(r.URL.Path, "/api/") {
			// Stricter CSP for API-only routes (JSON responses)
			w.Header().Set("Content-Security-Policy", strings.Join([]string{
				"default-src 'none'",
				"frame-ancestors 'none'",
			}, "; "))
		} else {
			// Full CSP for web UI routes
			w.Header().Set("Content-Security-Policy", strings.Join([]string{
				"default-src 'self'",
				"script-src 'self' 'unsafe-inline' 'unsafe-eval' blob:", // unsafe-eval needed for Alpine.js, blob for Ace workers
				"style-src 'self' 'unsafe-inline'",
				"img-src 'self' data: blob:",
				"font-src 'self'",
				"connect-src 'self'",
				"worker-src 'self' blob:", // Allow Ace Editor web workers
				"frame-ancestors 'none'",
				"form-action 'self'",
				"base-uri 'self'",
			}, "; "))
		}

		// HTTPS enforcement (only in production)
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")

		// Referrer policy
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")

		// Permissions policy
		w.Header().Set("Permissions-Policy", "camera=(), microphone=(), geolocation=()")

		next.ServeHTTP(w, r)
	})
}

// Logger logs HTTP requests at debug level and server errors at error level.
func Logger(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			start := time.Now()

			// Wrap response writer to capture status code
			wrapped := &responseWriter{ResponseWriter: w, statusCode: http.StatusOK}

			next.ServeHTTP(wrapped, r)

			level := slog.LevelDebug
			if wrapped.statusCode >= http.StatusInternalServerError {
				level = slog.LevelError
			}

			logger.Log(r.Context(), level, "request",
				"request_id", GetRequestID(r.Context()),
				"method", r.Method,
				"status", wrapped.statusCode,
				"duration", time.Since(start),
			)
		})
	}
}

// responseWriter wraps http.ResponseWriter to capture status code
type responseWriter struct {
	http.ResponseWriter
	statusCode  int
	wroteHeader bool
}

func (rw *responseWriter) Write(b []byte) (int, error) {
	// The underlying writer sends an implicit 200 if no final header was sent.
	rw.wroteHeader = true
	return rw.ResponseWriter.Write(b)
}

func (rw *responseWriter) WriteHeader(code int) {
	if !rw.wroteHeader && (code >= http.StatusOK || code == http.StatusSwitchingProtocols) {
		rw.statusCode = code
		rw.wroteHeader = true
	}
	rw.ResponseWriter.WriteHeader(code)
}

// Recovery recovers from panics and logs the error
func Recovery(logger *slog.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			defer func() {
				if err := recover(); err != nil {
					logger.Error("panic recovered",
						"error", err,
						"stack", string(debug.Stack()),
						"path", strings.ReplaceAll(strings.ReplaceAll(r.URL.Path, "\n", ""), "\r", ""),
					)
					http.Error(w, "Internal Server Error", http.StatusInternalServerError)
				}
			}()
			next.ServeHTTP(w, r)
		})
	}
}

// RequireAuthWithSettings checks for valid authentication with settings support
func RequireAuthWithSettings(authService *auth.Service, tokenRepo *repository.TokenRepository, settingsRepo *repository.SettingsRepository) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			// If authentication is completely disabled via env var, allow all requests
			if authService.IsAuthDisabled() {
				next.ServeHTTP(w, r)
				return
			}

			// First, check for API token in header
			if tokenRepo != nil {
				// Check Authorization header (Bearer token)
				authHeader := r.Header.Get("Authorization")
				if strings.HasPrefix(authHeader, "Bearer ") {
					token := strings.TrimPrefix(authHeader, "Bearer ")
					apiToken, err := tokenRepo.ValidateToken(r.Context(), token)
					if err == nil && apiToken != nil {
						// Valid API token, add to context and continue
						ctx := context.WithValue(r.Context(), ContextKeyAPIToken, apiToken)
						next.ServeHTTP(w, r.WithContext(ctx))
						return
					}
				}

				// Check X-API-Key header
				apiKey := r.Header.Get("X-API-Key")
				if apiKey != "" {
					apiToken, err := tokenRepo.ValidateToken(r.Context(), apiKey)
					if err == nil && apiToken != nil {
						// Valid API token, add to context and continue
						ctx := context.WithValue(r.Context(), ContextKeyAPIToken, apiToken)
						next.ServeHTTP(w, r.WithContext(ctx))
						return
					}
				}
			}

			// Fall back to session authentication
			sessionToken := auth.GetSessionFromRequest(r)
			if sessionToken != "" && authService.ValidateSession(sessionToken) {
				next.ServeHTTP(w, r)
				return
			}

			// If login is disabled via settings, allow anonymous snippet access
			// with write-level permissions. Admin routes must still prove knowledge
			// of the master password via RequireAdminWithPassword.
			if settingsRepo != nil {
				settings, err := settingsRepo.Get(r.Context())
				if err == nil && settings.DisableLogin {
					ctx := context.WithValue(r.Context(), ContextKeyAnonymousAccess, true)
					ctx = context.WithValue(ctx, ContextKeyAPIToken, &models.APIToken{
						ID:          0,
						Name:        "anonymous-disable-login",
						Permissions: PermissionWrite,
					})
					next.ServeHTTP(w, r.WithContext(ctx))
					return
				}
			}

			// No valid authentication found
			if strings.HasPrefix(r.URL.Path, "/api/") {
				http.Error(w, "Unauthorized", http.StatusUnauthorized)
			} else {
				http.Redirect(w, r, "/login", http.StatusSeeOther)
			}
		})
	}
}

const defaultMaxRateLimitEntries = 10000

// RateLimiter implements a simple in-memory rate limiter
type RateLimiter struct {
	requests   map[string][]time.Time
	mu         sync.RWMutex
	limit      int
	window     time.Duration
	maxEntries int
}

// NewRateLimiter creates a new rate limiter
func NewRateLimiter(limit int, window time.Duration) *RateLimiter {
	rl := &RateLimiter{
		requests:   make(map[string][]time.Time),
		limit:      limit,
		window:     window,
		maxEntries: defaultMaxRateLimitEntries,
	}

	// Start cleanup goroutine
	go rl.cleanup()

	return rl
}

// Middleware returns the rate limiting middleware
func (rl *RateLimiter) Middleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ip := getClientIP(r)
		now := time.Now()

		rl.mu.Lock()

		// Clean old requests for this IP
		var recent []time.Time
		for _, t := range rl.requests[ip] {
			if now.Sub(t) < rl.window {
				recent = append(recent, t)
			}
		}

		if len(recent) >= rl.limit {
			rl.mu.Unlock()
			w.Header().Set("Retry-After", strconv.Itoa(retryAfterSeconds(rl.window)))
			http.Error(w, "Too Many Requests", http.StatusTooManyRequests)
			return
		}

		evictRateLimitEntries(rl.requests, ip, now, rl.window, rl.maxEntries)
		rl.requests[ip] = append(recent, now)
		rl.mu.Unlock()

		next.ServeHTTP(w, r)
	})
}

func retryAfterSeconds(window time.Duration) int {
	if window <= 0 {
		return 1
	}
	secs := int(window / time.Second)
	if window%time.Second != 0 {
		secs++
	}
	if secs < 1 {
		secs = 1
	}
	return secs
}

// evictRateLimitEntries prunes expired entries and, if the map is still full,
// drops the key with the oldest recent request before inserting a new key.
func evictRateLimitEntries(requests map[string][]time.Time, key string, now time.Time, window time.Duration, maxEntries int) {
	if maxEntries <= 0 {
		maxEntries = defaultMaxRateLimitEntries
	}
	if _, exists := requests[key]; exists || len(requests) < maxEntries {
		return
	}

	var oldestKey string
	var oldestTime time.Time
	for k, times := range requests {
		var newest time.Time
		for _, t := range times {
			if now.Sub(t) < window && (newest.IsZero() || t.After(newest)) {
				newest = t
			}
		}
		if newest.IsZero() {
			delete(requests, k)
			continue
		}
		if oldestKey == "" || newest.Before(oldestTime) {
			oldestKey = k
			oldestTime = newest
		}
	}

	if len(requests) >= maxEntries && oldestKey != "" {
		delete(requests, oldestKey)
	}
}

// cleanup periodically removes old entries
func (rl *RateLimiter) cleanup() {
	ticker := time.NewTicker(5 * time.Minute)
	for range ticker.C {
		rl.mu.Lock()
		now := time.Now()
		for ip, times := range rl.requests {
			var recent []time.Time
			for _, t := range times {
				if now.Sub(t) < rl.window {
					recent = append(recent, t)
				}
			}
			if len(recent) == 0 {
				delete(rl.requests, ip)
			} else {
				rl.requests[ip] = recent
			}
		}
		rl.mu.Unlock()
	}
}

// TrustProxy controls whether to trust X-Forwarded-For headers
// Set to true only when behind a trusted reverse proxy
var TrustProxy = false

// canonicalIP keeps equivalent address spellings in the same rate-limit bucket.
func canonicalIP(value string) (string, bool) {
	address, err := netip.ParseAddr(strings.TrimSpace(value))
	if err != nil || address.Zone() != "" {
		return "", false
	}
	return address.Unmap().String(), true
}

// getClientIP trusts only the last address appended by the immediate proxy.
// SNIPO_TRUST_PROXY requires an isolated backend and a proxy that overwrites or
// appends the address it observes. Earlier chain entries may come from clients.
func getClientIP(r *http.Request) string {
	peer := r.RemoteAddr
	if host, _, err := net.SplitHostPort(peer); err == nil {
		peer = host
	}
	if normalized, ok := canonicalIP(peer); ok {
		peer = normalized
	}
	if !TrustProxy {
		return peer
	}

	if values := r.Header.Values("X-Forwarded-For"); len(values) > 0 {
		last := values[len(values)-1]
		if index := strings.LastIndex(last, ","); index >= 0 {
			last = last[index+1:]
		}
		if address, ok := canonicalIP(last); ok {
			return address
		}
		// Never fall back to an earlier attacker-selected chain entry.
		return peer
	}
	if values := r.Header.Values("X-Real-IP"); len(values) == 1 {
		if address, ok := canonicalIP(values[0]); ok {
			return address
		}
	}
	return peer
}

// ClientIP extracts the client IP using the configured proxy trust policy.
func ClientIP(r *http.Request) string {
	return getClientIP(r)
}

// CORS adds CORS headers for API requests
// For local-first deployment, CORS is restrictive by default.
// Configure SNIPO_ALLOWED_ORIGINS to allow specific cross-origin requests.
func CORS(allowedOrigins []string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			origin := r.Header.Get("Origin")

			// Check if origin is allowed
			if origin != "" {
				allowed := false

				// Check if wildcard is configured (development mode)
				for _, allowedOrigin := range allowedOrigins {
					if allowedOrigin == "*" {
						w.Header().Set("Access-Control-Allow-Origin", "*")
						allowed = true
						break
					} else if allowedOrigin == origin {
						w.Header().Set("Access-Control-Allow-Origin", origin)
						w.Header().Set("Access-Control-Allow-Credentials", "true")
						allowed = true
						break
					}
				}

				// If not explicitly allowed, check if same-origin
				if !allowed {
					requestHost := r.Host
					if origin == "http://"+requestHost || origin == "https://"+requestHost {
						w.Header().Set("Access-Control-Allow-Origin", origin)
						w.Header().Set("Access-Control-Allow-Credentials", "true")
					}
					// Otherwise, don't set CORS headers (browser will block cross-origin requests)
				}
			}

			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-API-Key")
			w.Header().Set("Access-Control-Max-Age", "86400")

			if r.Method == "OPTIONS" {
				w.WriteHeader(http.StatusNoContent)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
