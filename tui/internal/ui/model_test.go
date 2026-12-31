package ui

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/MohamedElashri/snipo/pkg/models"
	"github.com/MohamedElashri/snipo/tui/internal/api"
	"github.com/MohamedElashri/snipo/tui/internal/config"
	tea "github.com/charmbracelet/bubbletea"
)

func TestSubmitPreservesCodeAndVisibility(t *testing.T) {
	for _, mode := range []ViewMode{ViewCreate, ViewEdit} {
		t.Run(map[ViewMode]string{ViewCreate: "create", ViewEdit: "edit"}[mode], func(t *testing.T) {
			const content = "    indented()\n\n"
			var saved api.SnippetInput
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if err := json.NewDecoder(r.Body).Decode(&saved); err != nil {
					t.Error(err)
				}
				w.Header().Set("Content-Type", "application/json")
				_, _ = w.Write([]byte(`{"data":{"id":"example","title":"Example"}}`))
			}))
			defer server.Close()
			expires := time.Date(2030, 1, 1, 0, 0, 0, 0, time.UTC)
			snippet := &api.Snippet{ID: "example", Title: "Example", Content: content, IsPublic: true,
				Tags: []api.Tag{{Name: "API"}}, IsArchived: true, ExpiresAt: &expires, Folders: []api.Folder{{ID: 7}},
				Files: []api.File{{ID: 1, Filename: "main.txt", Content: "old"}, {ID: 2, Filename: "other.txt", Content: "unchanged"}}}

			m := Model{client: api.NewClient(server.URL, "token"), mode: mode, width: 100, height: 40, detailSnippet: snippet}
			m.initEditForm(snippet)
			m.textarea.SetValue(content)
			_, cmd := m.submitForm()
			if cmd == nil {
				t.Fatal("expected a save command")
			}
			if err, ok := cmd().(errMsg); ok {
				t.Fatalf("save failed: %v", err)
			}
			if len(saved.Tags) != 1 || saved.Tags[0] != "API" {
				t.Errorf("tag capitalization lost: %v", saved.Tags)
			}
			if saved.Content != content {
				t.Errorf("content = %q, want %q", saved.Content, content)
			}

			if mode == ViewEdit {
				if !saved.IsArchived || saved.ExpiresAt == nil || !saved.ExpiresAt.Equal(expires) || saved.FolderID == nil || *saved.FolderID != 7 {
					t.Errorf("metadata was lost: %+v", saved)
				}
				if len(saved.Files) != 2 || saved.Files[0].ID != 1 || saved.Files[0].Filename != "main.txt" || saved.Files[0].Content != content || saved.Files[1].Content != "unchanged" {
					t.Errorf("files were not preserved: %+v", saved.Files)
				}
			} else if saved.IsArchived || saved.ExpiresAt != nil || saved.FolderID != nil || len(saved.Files) != 0 {
				t.Errorf("new snippet inherited existing metadata: %+v", saved)
			}
			if saved.IsPublic != (mode == ViewEdit) {
				t.Errorf("public = %v for mode %v", saved.IsPublic, mode)
			}
		})
	}
}

func TestQuestionMarkInForm(t *testing.T) {
	m := Model{mode: ViewCreate, width: 100, height: 40}
	m.initCreateForm()
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
	got := next.(Model)
	if got.mode != ViewCreate || got.inputs[0].Value() != "?" {
		t.Fatalf("question mark lost draft: mode %v value %q", got.mode, got.inputs[0].Value())
	}
}

func TestNewNoteMarkdownPreviewPreservesDraft(t *testing.T) {
	m := Model{mode: ViewList, libraryKind: models.KindSnippet, width: 80, height: 24}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'N'}})
	m = next.(Model)
	if m.mode != ViewCreate || !m.noteForm || m.inputs[1].Value() != "markdown" {
		t.Fatal("N should start a Markdown note from the Snippets library")
	}
	m.inputs[0].SetValue("Release notes")
	const body = "# Preview heading\n\n"
	m.textarea.SetValue(body + strings.Repeat("Line of text\n\n", 30))
	draft := m.textarea.Value()
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyF2})
	m = next.(Model)
	if view := m.View(); !m.notePreview || !strings.Contains(view, " heading") || !strings.Contains(view, "back to writing") || strings.Contains(view, "# Preview") {
		t.Fatalf("expected a rendered Markdown preview: %q", view)
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyDown})
	m = next.(Model)
	if m.detailScroll != 1 {
		t.Fatal("expected preview to scroll")
	}
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	m = next.(Model)
	if m.notePreview || m.mode != ViewCreate || m.textarea.Value() != draft {
		t.Fatal("Escape should return to the original writing buffer")
	}
	m.inputs[1].SetValue("plaintext")
	next, _ = m.Update(tea.KeyMsg{Type: tea.KeyF2})
	if next.(Model).notePreview {
		t.Fatal("plain-text notes should stay in the writer")
	}
}

func TestPlainTextNoteReaderUsesBodyWithoutFileTabs(t *testing.T) {
	m := Model{mode: ViewDetail, width: 36, height: 24, detailSnippet: &api.Snippet{
		Kind: models.KindNote, Language: "plaintext", Title: "Notes", Content: "# literal text",
		Files: []api.File{{Filename: "hidden.txt", Content: "stale file content"}},
	}}
	view := m.View()
	if !strings.Contains(view, "# literal text") || strings.Contains(view, "hidden.txt") || strings.Contains(view, "stale file content") {
		t.Fatalf("expected the note's plain text without file tabs: %q", view)
	}
}
func TestCopySelectedFile(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS clipboard integration")
	}
	dir := t.TempDir()
	out := filepath.Join(dir, "copied")
	if err := os.WriteFile(filepath.Join(dir, "pbcopy"), []byte("#!/bin/sh\ncat > "+out+"\n"), 0700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	m := Model{mode: ViewDetail, selectedFileIdx: 1, detailSnippet: &api.Snippet{Content: "primary", Files: []api.File{{Content: "primary"}, {Content: "secondary"}}}}
	_, cmd := m.updateDetail(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'c'}})
	cmd()
	data, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "secondary" {
		t.Fatalf("copied %q", data)
	}
}
func TestEditSelectedFile(t *testing.T) {
	var saved api.SnippetInput
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPut || r.URL.Path != "/api/v1/snippets/files" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		if err := json.NewDecoder(r.Body).Decode(&saved); err != nil {
			t.Error(err)
		}
		_, _ = w.Write([]byte(`{"data":{"title":"saved"}}`))
	}))
	defer server.Close()
	snippet := &api.Snippet{
		ID: "files", Title: "Files", Content: "stored primary body", Language: "bash",
		Files: []api.File{
			{ID: 1, Filename: "main.go", Content: "primary", Language: "go"},
			{ID: 2, Filename: "other.py", Content: "secondary", Language: "python"},
		},
	}
	m := Model{mode: ViewDetail, allowedLanguages: []string{"go", "python"}, width: 100, height: 40, selectedFileIdx: 1, detailSnippet: snippet, client: api.NewClient(server.URL, "")}
	next, _ := m.updateDetail(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
	m = next.(Model)
	if m.textarea.Value() != "secondary" || m.inputs[1].Value() != "python" {
		t.Fatalf("editing wrong file: %q %q", m.textarea.Value(), m.inputs[1].Value())
	}
	m.textarea.SetValue("updated")
	m.selectedFileIdx = 0 // The editor keeps its file even if detail selection changes.
	_, cmd := m.submitForm()
	if cmd == nil {
		t.Fatal(m.err)
	}
	if result, ok := cmd().(errMsg); ok {
		t.Fatal(result)
	}
	if len(saved.Files) != 2 || saved.Files[0] != (api.FileInput{ID: 1, Filename: "main.go", Content: "primary", Language: "go"}) ||
		saved.Files[1] != (api.FileInput{ID: 2, Filename: "other.py", Content: "updated", Language: "python"}) {
		t.Fatalf("wrong file overwritten: %+v", saved.Files)
	}
	if saved.Content != snippet.Content || saved.Language != snippet.Language {
		t.Fatalf("top-level fields changed to %q/%q", saved.Content, saved.Language)
	}
}

func TestStaleEditAndFavoriteRepliesDoNotChangeSaveTarget(t *testing.T) {
	first := api.Snippet{ID: "first", Title: "First", Content: "first body", Language: "plaintext", Tags: []api.Tag{{Name: "tag"}}}
	second := api.Snippet{ID: "second", Title: "Second", Content: "second body", Language: "plaintext"}
	for _, tt := range []struct {
		name              string
		firstArrivesFirst bool
	}{
		{name: "older reply first", firstArrivesFirst: true},
		{name: "older reply last"},
	} {
		t.Run(tt.name, func(t *testing.T) {
			writes := make(chan api.SnippetInput, 1)
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var item api.Snippet
				switch r.Method + " " + r.URL.Path {
				case "GET /api/v1/snippets/first":
					item = first
				case "GET /api/v1/snippets/second":
					item = second
				case "POST /api/v1/snippets/first/favorite":
					item = api.Snippet{ID: first.ID, IsFavorite: true}
				case "PUT /api/v1/snippets/second":
					var input api.SnippetInput
					if err := json.NewDecoder(r.Body).Decode(&input); err != nil {
						t.Error(err)
					}
					writes <- input
					item = second
				default:
					t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					http.NotFound(w, r)
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]api.Snippet{"data": item})
			}))
			defer server.Close()

			m := Model{client: api.NewClient(server.URL, ""), mode: ViewList, width: 100, height: 40,
				snippets: []api.Snippet{first, second}, allowedLanguages: []string{"plaintext"}}
			send := func(msg tea.Msg) tea.Cmd {
				next, command := m.Update(msg)
				m = next.(Model)
				return command
			}
			favorite := send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}})
			if favorite == nil {
				t.Fatal("favorite toggle did not start")
			}
			openFirst := send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
			send(tea.KeyMsg{Type: tea.KeyDown})
			openSecond := send(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'e'}})
			if openFirst == nil || openSecond == nil {
				t.Fatal("both edit requests should start")
			}
			if tt.firstArrivesFirst {
				send(openFirst())
				if m.mode != ViewList {
					t.Fatal("a superseded reply opened the editor")
				}
				send(openSecond())
			} else {
				send(openSecond())
				send(openFirst())
			}
			send(favorite())
			if !m.snippets[0].IsFavorite || len(m.snippets[0].Tags) != 1 || m.snippets[1].IsFavorite {
				t.Fatal("favorite reply did not update just the matching list item's flag")
			}
			if m.mode != ViewEdit || m.textarea.Value() != second.Content || m.inputs[0].Value() != second.Title {
				t.Fatal("the newest edit request did not keep its title and body")
			}
			m.textarea.SetValue("edited second body")
			save := send(tea.KeyMsg{Type: tea.KeyCtrlS})
			if save == nil {
				t.Fatal("expected the selected item's save command")
			}
			if result, ok := save().(errMsg); ok {
				t.Fatal(result)
			}
			saved := <-writes
			if saved.Title != second.Title || saved.Content != "edited second body" {
				t.Fatalf("save payload = %+v", saved)
			}
		})
	}
}

func TestCanceledDetailRepliesCannotReplaceReopenedItem(t *testing.T) {
	item := api.Snippet{ID: "same-id", Title: "Item", Content: "newer body"}
	m := Model{mode: ViewList, snippets: []api.Snippet{item}}
	next, _ := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
	canceled := next.(Model).pendingOpen
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyEsc})
	next, _ = next.Update(tea.KeyMsg{Type: tea.KeyEnter})
	current := next.(Model).pendingOpen
	next, _ = next.Update(snippetLoadedMsg{request: current, snippet: &item})
	oldItem := item
	oldItem.Content = "stale body"
	next, _ = next.Update(snippetLoadedMsg{request: canceled, snippet: &oldItem})
	next, _ = next.Update(snippetLoadedMsg{request: canceled, err: fmt.Errorf("stale error")})
	loaded := next.(Model)
	if loaded.mode != ViewDetail || loaded.err != nil || loaded.detailSnippet == nil || loaded.detailSnippet.Content != item.Content {
		t.Fatal("canceled detail replies replaced the reopened item or its error state")
	}
}

func TestFavoriteTogglesAreOrderedWithoutResettingDetail(t *testing.T) {
	client := api.NewClient("", "")
	item := api.Snippet{ID: "selected", Title: "Selected"}
	m := Model{client: client, mode: ViewList, snippets: []api.Snippet{item}}
	key := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'f'}}
	next, cmd := m.Update(key)
	if cmd == nil {
		t.Fatal("the first toggle did not start")
	}
	next, cmd = next.Update(key)
	if cmd != nil {
		t.Fatal("the second toggle started before the first finished")
	}
	m = next.(Model)
	m.mode, m.detailSnippet, m.selectedFileIdx, m.detailScroll = ViewDetail, &item, 1, 3
	next, cmd = m.Update(favoriteChangedMsg{client: client, id: item.ID, favorite: true})
	if cmd == nil || !next.(Model).detailSnippet.IsFavorite {
		t.Fatal("the first reply did not apply its flag and start the queued toggle")
	}
	next, cmd = next.Update(favoriteChangedMsg{client: client, id: item.ID, favorite: false})
	got := next.(Model)
	if cmd != nil || got.detailSnippet.IsFavorite || got.snippets[0].IsFavorite || got.selectedFileIdx != 1 || got.detailScroll != 3 {
		t.Fatal("completing favorite toggles changed the file or scroll position")
	}
}

func TestLongSnippetAllowsNewlines(t *testing.T) {
	content := strings.Repeat("line\n", 250)
	for _, editing := range []bool{false, true} {
		m := Model{width: 100, height: 40}
		if editing {
			m.initEditForm(&api.Snippet{Content: content})
		} else {
			m.initCreateForm()
			m.textarea.SetValue(content)
		}
		m.textarea.Focus()
		before := m.textarea.Value()
		m.textarea, _ = m.textarea.Update(tea.KeyMsg{Type: tea.KeyEnter})
		if len(m.textarea.Value()) != len(before)+1 {
			t.Fatalf("editing=%v: Enter stopped working in a long snippet", editing)
		}
	}
}

func TestLanguageMetadataDoesNotAutocompleteAPIKey(t *testing.T) {
	m := Model{mode: ViewSettings, config: &config.Config{APIKey: "go"}}
	m.initSettingsForm()
	next, _ := m.Update(languagesLoadedMsg{languages: []string{"golang"}})
	got := next.(Model)
	if got.inputs[1].ShowSuggestions {
		t.Fatal("API key field acquired language suggestions")
	}
}

func TestHelpReturnsToSelectedSnippet(t *testing.T) {
	for _, key := range []tea.KeyMsg{{Type: tea.KeyRunes, Runes: []rune{'?'}}, {Type: tea.KeyEsc}} {
		m := Model{mode: ViewDetail, selectedFileIdx: 1, detailScroll: 12, detailSnippet: &api.Snippet{ID: "keep"}}
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'?'}})
		next, _ = next.(Model).Update(key)
		got := next.(Model)
		if got.mode != ViewDetail || got.selectedFileIdx != 1 || got.detailScroll != 12 || got.detailSnippet.ID != "keep" {
			t.Fatalf("help lost position: %+v", got)
		}
	}
}

func TestSuccessfulRetryClearsOldError(t *testing.T) {
	request := &snippetOpenRequest{id: "ok"}
	for _, message := range []tea.Msg{snippetsLoadedMsg{}, snippetLoadedMsg{request: request, snippet: &api.Snippet{ID: "ok"}}, successMsg{message: "Saved"}} {
		m := Model{mode: ViewList, err: fmt.Errorf("connection refused")}
		if _, ok := message.(snippetLoadedMsg); ok {
			m.mode, m.pendingOpen = ViewDetail, request
		}
		next, _ := m.Update(message)
		if next.(Model).err != nil {
			t.Fatalf("successful %T kept old error", message)
		}
	}
}
