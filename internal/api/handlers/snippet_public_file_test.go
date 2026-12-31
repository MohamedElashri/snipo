package handlers

import (
	"context"
	"mime"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MohamedElashri/snipo/internal/repository"
	"github.com/MohamedElashri/snipo/internal/services"
	"github.com/MohamedElashri/snipo/internal/testutil"
	"github.com/MohamedElashri/snipo/internal/validation"
	"github.com/MohamedElashri/snipo/pkg/models"
)

func TestGetPublicFileEscapesContentDisposition(t *testing.T) {
	setup := func(t *testing.T) *services.SnippetService {
		t.Helper()
		db := testutil.TestDB(t)
		db.SetMaxOpenConns(1)
		snippetRepo := repository.NewSnippetRepository(db)
		fileRepo := repository.NewSnippetFileRepository(db)
		return services.NewSnippetService(snippetRepo, testutil.TestLogger()).WithFileRepo(fileRepo)
	}

	t.Run("stored filename with special characters", func(t *testing.T) {
		svc := setup(t)
		handler := NewSnippetHandler(svc)
		ctx := context.Background()
		name := "weird\"; evil=1\r\nX-Injected: yes.txt"
		snippet, err := svc.Create(ctx, &models.SnippetInput{
			Title:    "Special filename",
			Language: "plaintext",
			IsPublic: true,
			Files: []models.SnippetFileInput{
				{Filename: name, Content: "hello", Language: "plaintext"},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		req := httptest.NewRequest(http.MethodGet, "/api/v1/snippets/public/id/files/file", nil)
		req = withURLParams(req, map[string]string{"id": snippet.ID, "filename": name})
		w := httptest.NewRecorder()
		handler.GetPublicFile(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		if w.Header().Get("X-Injected") != "" {
			t.Fatal("header injection occurred")
		}
		cd := w.Header().Get("Content-Disposition")
		if strings.ContainsAny(cd, "\r\n") {
			t.Fatalf("Content-Disposition contains newline: %q", cd)
		}
		mediaType, params, err := mime.ParseMediaType(cd)
		if err != nil {
			t.Fatalf("ParseMediaType(%q) failed: %v", cd, err)
		}
		wantName := validation.SanitizeFilename(name)
		if mediaType != "inline" || params["filename"] != wantName {
			t.Fatalf("parsed (%q, %v), want (inline, %q)", mediaType, params, wantName)
		}
	})

	t.Run("legacy single-file snippet does not reflect raw URL param", func(t *testing.T) {
		svc := setup(t)
		handler := NewSnippetHandler(svc)
		ctx := context.Background()
		snippet, err := svc.Create(ctx, &models.SnippetInput{
			Title:    "Legacy snippet",
			Content:  "legacy body",
			Language: "plaintext",
			IsPublic: true,
		})
		if err != nil {
			t.Fatal(err)
		}
		attacker := "evil\"; filename=\"fake.exe"
		req := httptest.NewRequest(http.MethodGet, "/api/v1/snippets/public/id/files/file", nil)
		req = withURLParams(req, map[string]string{"id": snippet.ID, "filename": attacker})
		w := httptest.NewRecorder()
		handler.GetPublicFile(w, req)

		if w.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200: %s", w.Code, w.Body.String())
		}
		cd := w.Header().Get("Content-Disposition")
		if strings.Contains(cd, "evil") || strings.Contains(cd, "fake.exe") {
			t.Fatalf("Content-Disposition reflected raw URL param: %q", cd)
		}
		mediaType, params, err := mime.ParseMediaType(cd)
		if err != nil {
			t.Fatalf("ParseMediaType(%q) failed: %v", cd, err)
		}
		if mediaType != "inline" || params["filename"] != "snippet.txt" {
			t.Fatalf("parsed (%q, %v), want (inline, snippet.txt)", mediaType, params)
		}
		if w.Body.String() != "legacy body" {
			t.Fatalf("body = %q, want %q", w.Body.String(), "legacy body")
		}
	})
}
