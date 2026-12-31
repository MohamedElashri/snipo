package auth

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/argon2"
)

// Common errors
var (
	ErrInvalidCredentials = errors.New("invalid credentials")
	ErrSessionExpired     = errors.New("session expired")
	ErrInvalidToken       = errors.New("invalid token")
)

// Argon2id parameters (OWASP recommended)
const (
	argonTime    = 1
	argonMemory  = 64 * 1024
	argonThreads = 4
	argonKeyLen  = 32
)

const (
	maxConcurrentPasswordChecks = 2
	passwordWaitTimeout         = 100 * time.Millisecond
)

// Config holds authentication configuration
type Config struct {
	MasterPasswordHash string
	SessionSecret      string
	SessionDuration    time.Duration
}

// Service handles authentication
type Service struct {
	db                 *sql.DB
	masterPasswordHash string
	sessionSecret      string
	sessionDuration    time.Duration
	logger             *slog.Logger
	failedAttempts     *FailedLoginTracker
	authDisabled       bool // If true, authentication is completely bypassed
	sessionHMACKey     []byte
	passwordSem        chan struct{} // Bound memory-heavy password checks across all callers.
}

// FailedLoginTracker tracks failed login attempts per IP for progressive delays
type FailedLoginTracker struct {
	attempts map[string]*loginAttempt
	mu       sync.RWMutex
}

type loginAttempt struct {
	count    int
	lastFail time.Time
	inFlight bool
}

// NewFailedLoginTracker creates a new tracker
func NewFailedLoginTracker() *FailedLoginTracker {
	tracker := &FailedLoginTracker{
		attempts: make(map[string]*loginAttempt),
	}
	// Start cleanup goroutine
	go tracker.cleanup()
	return tracker
}

// RecordFailure records a failed login attempt
func (t *FailedLoginTracker) RecordFailure(ip string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if t.attempts[ip] == nil {
		t.attempts[ip] = &loginAttempt{}
	}
	// Six failures already reach the maximum delay; never let the counter overflow.
	if t.attempts[ip].count < 6 {
		t.attempts[ip].count++
	}
	t.attempts[ip].lastFail = time.Now()
}

// RecordSuccess clears failed attempts for an IP
func (t *FailedLoginTracker) RecordSuccess(ip string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	delete(t.attempts, ip)
}

// GetDelay returns the delay duration before next login attempt is allowed
// Progressive delays: 0s, 1s, 2s, 4s, 8s, 16s, 30s (max)
func (t *FailedLoginTracker) GetDelay(ip string) time.Duration {
	t.mu.RLock()
	defer t.mu.RUnlock()

	attempt := t.attempts[ip]
	if attempt == nil {
		return 0
	}
	return attempt.remainingDelay(time.Now())
}

func (a *loginAttempt) remainingDelay(now time.Time) time.Duration {
	if a.count == 0 {
		return 0
	}

	// Calculate delay: 2^(attempts-1) seconds, max 30 seconds
	delaySeconds := 30
	if a.count < 6 {
		delaySeconds = 1 << (a.count - 1)
	}

	elapsed := now.Sub(a.lastFail)
	requiredDelay := time.Duration(delaySeconds) * time.Second

	if elapsed >= requiredDelay {
		return 0
	}
	return requiredDelay - elapsed
}

// BeginAttempt checks whether ip is delayed or already has a verification in flight.
// If allowed, it reserves the IP slot so concurrent requests from the same IP cannot bypass delays.
func (t *FailedLoginTracker) BeginAttempt(ip string) (time.Duration, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if attempt := t.attempts[ip]; attempt != nil {
		if delay := attempt.remainingDelay(time.Now()); delay > 0 {
			return delay, false
		}
		if attempt.inFlight {
			return time.Second, false
		}
		attempt.inFlight = true
		return 0, true
	}
	t.attempts[ip] = &loginAttempt{inFlight: true}
	return 0, true
}

// EndAttempt finishes an in-flight verification attempt and records the result.
func (t *FailedLoginTracker) EndAttempt(ip string, valid bool) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if valid {
		delete(t.attempts, ip)
		return
	}
	if t.attempts[ip] == nil {
		t.attempts[ip] = &loginAttempt{}
	}
	t.attempts[ip].inFlight = false
	if t.attempts[ip].count < 6 {
		t.attempts[ip].count++
	}
	t.attempts[ip].lastFail = time.Now()
}

// CancelAttempt releases an in-flight reservation without recording a failure.
func (t *FailedLoginTracker) CancelAttempt(ip string) {
	t.mu.Lock()
	defer t.mu.Unlock()

	if attempt := t.attempts[ip]; attempt != nil {
		attempt.inFlight = false
		if attempt.count == 0 {
			delete(t.attempts, ip)
		}
	}
}

// cleanup removes old entries periodically
func (t *FailedLoginTracker) cleanup() {
	ticker := time.NewTicker(10 * time.Minute)
	for range ticker.C {
		t.mu.Lock()
		now := time.Now()
		for ip, attempt := range t.attempts {
			// Remove entries older than 1 hour unless a check is currently active.
			if !attempt.inFlight && now.Sub(attempt.lastFail) > time.Hour {
				delete(t.attempts, ip)
			}
		}
		t.mu.Unlock()
	}
}

// NewService creates a new authentication service
// The master password is hashed at startup using Argon2id for secure storage in memory
// If a pre-hashed password is provided, it's used directly without re-hashing
// If authDisabled is true, authentication is completely bypassed (use with external auth)
func NewService(db *sql.DB, masterPassword, sessionSecret string, sessionDuration time.Duration, logger *slog.Logger, authDisabled bool) *Service {
	var passwordHash string

	// If auth is disabled, skip all password processing
	if authDisabled {
		logger.Warn("⚠️  AUTHENTICATION DISABLED - All requests will be accepted without verification",
			"security_risk", "high",
			"recommendation", "Only use this behind a trusted authentication proxy (e.g., Authelia, Authentik) or in secure local environments")
	} else {
		// Check if password is already hashed (Argon2id format)
		if strings.HasPrefix(masterPassword, "$argon2id$") {
			passwordHash = masterPassword
			logger.Info("using pre-hashed master password (Argon2id)")
		} else {
			// Hash the master password at startup so plaintext is never stored in memory
			var err error
			passwordHash, err = HashPassword(masterPassword)
			if err != nil {
				logger.Error("failed to hash master password", "error", err)
				// Fall back to plaintext comparison if hashing fails (should never happen)
				passwordHash = masterPassword
			} else {
				logger.Info("master password hashed with Argon2id")
			}
		}
	}

	sessionHMACKey := deriveHMACKey(sessionSecret, "snipo-session-hmac")

	return &Service{
		db:                 db,
		masterPasswordHash: passwordHash,
		sessionSecret:      sessionSecret,
		sessionDuration:    sessionDuration,
		logger:             logger,
		failedAttempts:     NewFailedLoginTracker(),
		authDisabled:       authDisabled,
		sessionHMACKey:     sessionHMACKey,
		passwordSem:        make(chan struct{}, maxConcurrentPasswordChecks),
	}
}

// IsAuthDisabled returns whether authentication is disabled
func (s *Service) IsAuthDisabled() bool {
	return s.authDisabled
}

// VerifyPassword checks if the provided password matches the master password
func (s *Service) VerifyPassword(password string) bool {
	// If auth is disabled, always return true
	if s.authDisabled {
		return true
	}
	s.passwordSem <- struct{}{}
	defer func() { <-s.passwordSem }()
	return VerifyPasswordHash(password, s.masterPasswordHash)
}

// VerifyPasswordWithDelay checks password and enforces progressive delays
// Returns: valid bool, remainingDelay time.Duration
func (s *Service) VerifyPasswordWithDelay(password, clientIP string) (bool, time.Duration) {
	if s.authDisabled {
		return true, 0
	}
	// Check per-IP delay and prevent concurrent checks from the same IP before touching Argon2.
	if delay, ok := s.failedAttempts.BeginAttempt(clientIP); !ok {
		return false, delay
	}

	// Bound concurrent Argon2 workspaces without letting one client lock out everyone else.
	timer := time.NewTimer(passwordWaitTimeout)
	defer timer.Stop()
	select {
	case s.passwordSem <- struct{}{}:
		defer func() { <-s.passwordSem }()
	case <-timer.C:
		s.failedAttempts.CancelAttempt(clientIP)
		return false, time.Second
	}

	if VerifyPasswordHash(password, s.masterPasswordHash) {
		s.failedAttempts.EndAttempt(clientIP, true)
		return true, 0
	}

	s.failedAttempts.EndAttempt(clientIP, false)
	s.logger.Warn("failed login attempt", "ip", strings.ReplaceAll(strings.ReplaceAll(clientIP, "\n", ""), "\r", ""))
	return false, 0
}

// CreateSession creates a new session and returns the session token
func (s *Service) CreateSession() (string, error) {
	// Generate random token
	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return "", fmt.Errorf("failed to generate session token: %w", err)
	}
	token := base64.URLEncoding.EncodeToString(tokenBytes)

	// ALWAYS use the secure HMAC-SHA256 hash for new sessions
	tokenHash := s.hashToken(token)

	// Generate session ID
	idBytes := make([]byte, 16)
	if _, err := rand.Read(idBytes); err != nil {
		return "", fmt.Errorf("failed to generate session ID: %w", err)
	}
	sessionID := hex.EncodeToString(idBytes)

	// Calculate expiry
	expiresAt := time.Now().Add(s.sessionDuration)

	// Store session
	_, err := s.db.Exec(
		"INSERT INTO sessions (id, token_hash, expires_at) VALUES (?, ?, ?)",
		sessionID, tokenHash, expiresAt,
	)
	if err != nil {
		return "", fmt.Errorf("failed to create session: %w", err)
	}

	s.logger.Info("session created", "session_id", sessionID, "expires_at", expiresAt)
	return token, nil
}

// ValidateSession checks if a session token is valid.
func (s *Service) ValidateSession(token string) bool {
	if token == "" {
		return false
	}

	tokenHash := s.hashToken(token)
	var expiresAt time.Time
	var sessionID string
	err := s.db.QueryRow(
		"SELECT id, expires_at FROM sessions WHERE token_hash = ?",
		tokenHash,
	).Scan(&sessionID, &expiresAt)

	if err == nil {
		if time.Now().After(expiresAt) {
			_, _ = s.db.Exec("DELETE FROM sessions WHERE token_hash = ?", tokenHash)
			return false
		}
		return true
	}

	return false
}

// InvalidateSession removes a session
func (s *Service) InvalidateSession(token string) error {
	tokenHash := s.hashToken(token)
	_, err := s.db.Exec("DELETE FROM sessions WHERE token_hash = ?", tokenHash)
	return err
}

// CleanupExpiredSessions removes all expired sessions
func (s *Service) CleanupExpiredSessions() error {
	result, err := s.db.Exec("DELETE FROM sessions WHERE expires_at < ?", time.Now())
	if err != nil {
		return err
	}

	rows, _ := result.RowsAffected()
	if rows > 0 {
		s.logger.Info("cleaned up expired sessions", "count", rows)
	}
	return nil
}

// SetSessionCookie sets the session cookie on the response
func (s *Service) SetSessionCookie(w http.ResponseWriter, token string) {
	http.SetCookie(w, &http.Cookie{
		Name:     "snipo_session",
		Value:    token,
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   int(s.sessionDuration.Seconds()),
	})
}

// ClearSessionCookie clears the session cookie
func (s *Service) ClearSessionCookie(w http.ResponseWriter) {
	http.SetCookie(w, &http.Cookie{
		Name:     "snipo_session",
		Value:    "",
		Path:     "/",
		HttpOnly: true,
		Secure:   true,
		SameSite: http.SameSiteStrictMode,
		MaxAge:   -1,
	})
}

// GetSessionFromRequest extracts the session token from the request.
// It checks the session cookie first, then the Authorization: Bearer header.
// API tokens (X-API-Key) are handled separately by the auth middleware.
func GetSessionFromRequest(r *http.Request) string {
	// Check cookie first
	cookie, err := r.Cookie("snipo_session")
	if err == nil && cookie.Value != "" {
		return cookie.Value
	}

	// Check Authorization header
	authHeader := r.Header.Get("Authorization")
	if strings.HasPrefix(authHeader, "Bearer ") {
		return strings.TrimPrefix(authHeader, "Bearer ")
	}

	return ""
}

// hashToken creates an HMAC-SHA256 hash of the token using the derived session HMAC key.
func (s *Service) hashToken(token string) string {
	h := hmac.New(sha256.New, s.sessionHMACKey)
	h.Write([]byte(token))
	return hex.EncodeToString(h.Sum(nil))
}

// deriveHMACKey derives a domain-separated HMAC key from the session secret.
func deriveHMACKey(secret, domain string) []byte {
	h := hmac.New(sha256.New, []byte(secret))
	h.Write([]byte(domain))
	return h.Sum(nil)
}

// HashPassword creates an Argon2id hash of a password
func HashPassword(password string) (string, error) {
	salt := make([]byte, 16)
	if _, err := rand.Read(salt); err != nil {
		return "", err
	}

	hash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)

	// Encode as: $argon2id$salt$hash
	return fmt.Sprintf("$argon2id$%s$%s",
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(hash),
	), nil
}

// VerifyPasswordHash checks password against an Argon2id hash
func VerifyPasswordHash(password, encodedHash string) bool {
	parts := strings.Split(encodedHash, "$")
	if len(parts) != 4 || parts[1] != "argon2id" {
		return false
	}

	salt, err := base64.RawStdEncoding.DecodeString(parts[2])
	if err != nil {
		return false
	}

	hash, err := base64.RawStdEncoding.DecodeString(parts[3])
	if err != nil {
		return false
	}

	computedHash := argon2.IDKey([]byte(password), salt, argonTime, argonMemory, argonThreads, argonKeyLen)

	return subtle.ConstantTimeCompare(hash, computedHash) == 1
}
