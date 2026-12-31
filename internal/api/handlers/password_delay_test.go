package handlers

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/MohamedElashri/snipo/internal/auth"
	"github.com/MohamedElashri/snipo/internal/repository"
	"github.com/MohamedElashri/snipo/internal/testutil"
	"github.com/MohamedElashri/snipo/pkg/models"
)

func TestTokenCreateAndDeleteEnforcePasswordDelay(t *testing.T) {
	db := testutil.TestDB(t)
	tokenRepo := repository.NewTokenRepository(db, []byte("fixture-secret"))
	settingsRepo := repository.NewSettingsRepository(db)
	authSvc := auth.NewService(db, "correct-password", "fixture-secret", time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)), false)
	handler := NewTokenHandler(tokenRepo, settingsRepo, authSvc)

	created, err := tokenRepo.Create(t.Context(), &models.APITokenInput{Name: "existing", Permissions: "read"})
	if err != nil {
		t.Fatal(err)
	}

	t.Run("create", func(t *testing.T) {
		for i, wantCode := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
			req := httptest.NewRequest(http.MethodPost, "/api/v1/tokens", bytes.NewBufferString(`{"name":"t1","password":"wrong"}`))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = "198.51.100.10:1234"
			w := httptest.NewRecorder()
			handler.Create(w, req)
			if w.Code != wantCode {
				t.Fatalf("attempt %d: got %d, want %d: %s", i+1, w.Code, wantCode, w.Body.String())
			}
			if wantCode == http.StatusTooManyRequests && w.Header().Get("Retry-After") == "" {
				t.Fatal("missing Retry-After header")
			}
		}
	})

	t.Run("delete", func(t *testing.T) {
		target := fmt.Sprintf("/api/v1/tokens/%d", created.ID)
		for i, wantCode := range []int{http.StatusUnauthorized, http.StatusTooManyRequests} {
			req := httptest.NewRequest(http.MethodDelete, target, bytes.NewBufferString(`{"password":"wrong"}`))
			req.Header.Set("Content-Type", "application/json")
			req.RemoteAddr = "198.51.100.11:1234"
			req = withURLParams(req, map[string]string{"id": fmt.Sprintf("%d", created.ID)})
			w := httptest.NewRecorder()
			handler.Delete(w, req)
			if w.Code != wantCode {
				t.Fatalf("attempt %d: got %d, want %d: %s", i+1, w.Code, wantCode, w.Body.String())
			}
			if wantCode == http.StatusTooManyRequests && w.Header().Get("Retry-After") == "" {
				t.Fatal("missing Retry-After header")
			}
		}
	})
}

func TestSettingsDisableLoginEnforcesPasswordDelay(t *testing.T) {
	db := testutil.TestDB(t)
	settingsRepo := repository.NewSettingsRepository(db)
	authSvc := auth.NewService(db, "correct-password", "fixture-secret", time.Hour, slog.New(slog.NewTextHandler(io.Discard, nil)), false)
	handler := NewSettingsHandler(settingsRepo, authSvc)

	for i, wantCode := range []int{http.StatusForbidden, http.StatusTooManyRequests} {
		req := httptest.NewRequest(http.MethodPut, "/api/v1/settings", bytes.NewBufferString(`{"disable_login":true,"password":"wrong"}`))
		req.Header.Set("Content-Type", "application/json")
		req.RemoteAddr = "198.51.100.12:1234"
		w := httptest.NewRecorder()
		handler.Update(w, req)
		if w.Code != wantCode {
			t.Fatalf("attempt %d: got %d, want %d: %s", i+1, w.Code, wantCode, w.Body.String())
		}
		if wantCode == http.StatusTooManyRequests && w.Header().Get("Retry-After") == "" {
			t.Fatal("missing Retry-After header")
		}
	}
}
