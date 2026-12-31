package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/MohamedElashri/snipo/pkg/models"
	"github.com/MohamedElashri/snipo/tui/internal/api"
	tea "github.com/charmbracelet/bubbletea"
)

func TestNoteConflictKeepsDraftAndSavesOnlyAfterReview(t *testing.T) {
	original := api.Snippet{ID: "note", Kind: models.KindNote, Revision: 1, Title: "Original", Language: "markdown", IsPublic: true}
	expires := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
	latest := api.Snippet{
		ID: "note", Kind: models.KindNote, Revision: 2, Title: "Remote title", Language: "markdown",
		Content: "Remote body", Description: "Remote description", IsArchived: true, ExpiresAt: &expires,
		Tags: []api.Tag{{Name: "remote"}}, Folders: []api.Folder{{ID: 11}},
	}
	newer := latest
	newer.Revision = 3
	newer.Description = "Newer description"
	updates := make(chan api.SnippetInput, 3)
	var attempts atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/snippets/note" {
			t.Errorf("unexpected route %s", r.URL.Path)
			http.NotFound(w, r)
			return
		}
		if r.Method == http.MethodPut {
			var input api.SnippetInput
			if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
				t.Error(err)
			}
			updates <- input
			if attempts.Add(1) < 3 {
				w.WriteHeader(http.StatusConflict)
				_, _ = fmt.Fprint(w, `{"error":{"code":"NOTE_CONFLICT","message":"The note changed"}}`)
				return
			}
		}
		item := latest
		if attempts.Load() >= 2 {
			item = newer
		}
		_ = json.NewEncoder(w).Encode(map[string]api.Snippet{"data": item})
	}))
	defer server.Close()

	m := Model{client: api.NewClient(server.URL, ""), mode: ViewEdit, width: 100, height: 40, detailSnippet: &original}
	m.initEditForm(&original)
	m.inputs[0].SetValue("Draft title")
	m.inputs[1].SetValue("plaintext")
	const draft = "Draft body\n\n"
	m.textarea.SetValue(draft)
	send := func(msg tea.Msg) tea.Cmd {
		updated, cmd := m.Update(msg)
		m = updated.(Model)
		return cmd
	}

	save := send(tea.KeyMsg{Type: tea.KeyCtrlS})
	if save == nil || !m.noteSaving {
		t.Fatal("expected the note to start saving")
	}
	if send(tea.KeyMsg{Type: tea.KeyCtrlS}) != nil {
		t.Fatal("another save started while a note save was in flight")
	}
	if send(save()) != nil || m.mode != ViewNoteConflict {
		t.Fatal("the conflict did not open the review screen")
	}
	if view := m.View(); !strings.Contains(view, "Remote body") || !strings.Contains(view, "Private") {
		t.Fatalf("the review did not display the latest saved note: %q", view)
	}
	first := <-updates
	if first.Revision == nil || *first.Revision != 1 {
		t.Fatalf("initial revision = %v, want 1", first.Revision)
	}

	if send(tea.KeyMsg{Type: tea.KeyEsc}) != nil || m.mode != ViewEdit || m.textarea.Value() != draft || m.inputs[0].Value() != "Draft title" {
		t.Fatal("leaving the review changed the draft")
	}
	if send(tea.KeyMsg{Type: tea.KeyCtrlS}) != nil || m.mode != ViewNoteConflict {
		t.Fatal("saving an unresolved conflict should reopen review")
	}
	if send(tea.KeyMsg{Type: tea.KeyEnter}) != nil || m.mode != ViewEdit || attempts.Load() != 1 {
		t.Fatal("accepting the reviewed revision should return to editing without saving")
	}
	if m.textarea.Value() != draft || m.inputs[0].Value() != "Remote title" || m.inputs[1].Value() != "plaintext" {
		t.Fatal("review did not keep the draft, apply newer metadata, and retain an unconflicted format edit")
	}

	save = send(tea.KeyMsg{Type: tea.KeyCtrlS})
	if save == nil || send(save()) != nil || m.mode != ViewNoteConflict || m.noteConflict.Revision != 3 {
		t.Fatal("another concurrent edit did not require a new review")
	}
	second := <-updates
	if second.Revision == nil || *second.Revision != 2 || second.Content != draft || second.IsPublic || !second.IsArchived ||
		second.ExpiresAt == nil || !second.ExpiresAt.Equal(expires) || second.FolderID == nil || *second.FolderID != 11 ||
		second.Description != latest.Description || len(second.Tags) != 1 || second.Tags[0] != "remote" {
		t.Fatalf("retry lost the draft or newer metadata: %+v", second)
	}
	if send(tea.KeyMsg{Type: tea.KeyEnter}) != nil {
		t.Fatal("accepting another revision should not save")
	}
	save = send(tea.KeyMsg{Type: tea.KeyCtrlS})
	if save == nil {
		t.Fatal("expected an explicit save after second review")
	}
	send(save())
	third := <-updates
	if m.mode != ViewList || third.Revision == nil || *third.Revision != 3 || third.Description != newer.Description || third.Content != draft {
		t.Fatal("note was not saved against the second reviewed revision")
	}
}

func TestUnavailableNoteKeepsDraft(t *testing.T) {
	tests := []struct {
		name      string
		status    int
		response  string
		latest    string
		wantError string
	}{
		{"deleted", 404, `{"error":{"code":"NOT_FOUND"}}`, "", "the note was deleted"},
		{"converted", 400, `{"error":{"code":"VALIDATION_ERROR","details":[{"field":"kind"}]}}`, "", "no longer a note"},
		{"deleted during review", 409, `{"error":{"code":"NOTE_CONFLICT"}}`, `{"data":{"kind":"note","deleted_at":"2030-01-01T00:00:00Z"}}`, "the note was deleted"},
		{"converted during review", 409, `{"error":{"code":"NOTE_CONFLICT"}}`, `{"data":{"kind":"snippet"}}`, "no longer a note"},
		{"folder overview", 409, `{"error":{"code":"NOTE_OVERVIEW","message":"Remove the overview"}}`, "", "Remove the overview"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodGet {
					if tt.latest == "" {
						t.Error("unexpected review request")
					}
					_, _ = fmt.Fprint(w, tt.latest)
					return
				}
				w.WriteHeader(tt.status)
				_, _ = fmt.Fprint(w, tt.response)
			}))
			defer server.Close()

			note := &api.Snippet{ID: "note", Kind: models.KindNote, Revision: 1, Title: "Note", Language: "plaintext"}
			m := Model{client: api.NewClient(server.URL, ""), mode: ViewEdit, width: 80, height: 24, detailSnippet: note}
			m.initEditForm(note)
			m.textarea.SetValue("My draft")
			next, command := m.Update(tea.KeyMsg{Type: tea.KeyCtrlS})
			next, command = next.Update(command())
			got := next.(Model)
			if command != nil || got.mode != ViewEdit || got.textarea.Value() != "My draft" || got.noteSaving {
				t.Fatal("an unavailable note discarded the draft or left the editor locked")
			}
			if got.err == nil || !strings.Contains(got.err.Error(), tt.wantError) {
				t.Fatalf("error = %v, want %q", got.err, tt.wantError)
			}
		})
	}
}
