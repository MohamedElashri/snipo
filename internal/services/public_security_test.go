package services

import (
	"errors"
	"testing"
	"time"

	"github.com/MohamedElashri/snipo/internal/repository"
	"github.com/MohamedElashri/snipo/internal/testutil"
	"github.com/MohamedElashri/snipo/pkg/models"
)

func TestTrashRevokesPublicAccess(t *testing.T) {
	db := testutil.TestDB(t)
	// The in-memory SQLite database is private to its connection.
	db.SetMaxOpenConns(1)
	repo := repository.NewSnippetRepository(db)
	svc := NewSnippetService(repo, testutil.TestLogger())
	ctx := testutil.TestContext()
	snippet, err := svc.Create(ctx, &models.SnippetInput{Title: "Public revocation", Content: "private after trash", Language: "plaintext", IsPublic: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.GetByIDPublic(ctx, snippet.ID); err != nil {
		t.Fatal(err)
	}
	if err = repo.Delete(ctx, snippet.ID, false); err != nil {
		t.Fatal(err)
	}
	stored, err := repo.GetByID(ctx, snippet.ID)
	if err != nil || stored == nil || stored.DeletedAt == nil {
		t.Fatal("fixture not soft-deleted", err)
	}
	if _, err = svc.GetByIDPublic(ctx, snippet.ID); !errors.Is(err, ErrSnippetNotFound) {
		t.Fatalf("trashed snippet still public: %v", err)
	}
	if err = repo.Restore(ctx, snippet.ID); err != nil {
		t.Fatal(err)
	}
	if _, err = svc.GetByIDPublic(ctx, snippet.ID); err != nil {
		t.Fatal("restored public snippet unavailable", err)
	}
}

func TestExpiredAndArchivedSnippetsBlockPublicAccess(t *testing.T) {
	db := testutil.TestDB(t)
	db.SetMaxOpenConns(1)
	repo := repository.NewSnippetRepository(db)
	svc := NewSnippetService(repo, testutil.TestLogger())
	ctx := testutil.TestContext()

	past := time.Now().UTC().Add(-time.Hour)
	expired, err := svc.Create(ctx, &models.SnippetInput{
		Title: "Expired public", Content: "no longer public", Language: "plaintext",
		IsPublic: true, ExpiresAt: &past,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.GetByIDPublic(ctx, expired.ID); !errors.Is(err, ErrSnippetNotFound) {
		t.Fatalf("expired snippet still public: %v", err)
	}

	archived, err := svc.Create(ctx, &models.SnippetInput{
		Title: "Archived public", Content: "hidden when archived", Language: "plaintext",
		IsPublic: true, IsArchived: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = svc.GetByIDPublic(ctx, archived.ID); !errors.Is(err, ErrSnippetNotFound) {
		t.Fatalf("archived snippet still public: %v", err)
	}
}
