package ui

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/MohamedElashri/snipo/pkg/models"
	"github.com/MohamedElashri/snipo/tui/internal/api"
	tea "github.com/charmbracelet/bubbletea"
)

type noteSaveFailedMsg struct {
	latest *api.Snippet
	err    error
}

var (
	errNoteDeleted   = errors.New("the note was deleted. Your draft is still open")
	errNoteConverted = errors.New("the item is no longer a note. Your draft is still open")
)

func saveNote(client *api.Client, id string, input api.SnippetInput) tea.Cmd {
	return func() tea.Msg {
		saved, err := client.UpdateSnippet(id, input)
		if err == nil {
			return successMsg{message: fmt.Sprintf("Updated %s: %s", itemLabel(input.Kind), saved.Title), noteSave: true}
		}
		var response *api.RequestError
		if !errors.As(err, &response) {
			return noteSaveFailedMsg{err: err}
		}
		switch {
		case response.StatusCode == http.StatusNotFound:
			return noteSaveFailedMsg{err: errNoteDeleted}
		case response.Code == "VALIDATION_ERROR" && response.HasField("kind"):
			return noteSaveFailedMsg{err: errNoteConverted}
		case response.StatusCode == http.StatusConflict && response.Code == "NOTE_CONFLICT":
			latest, err := client.GetSnippet(id)
			if err != nil {
				if errors.As(err, &response) && response.StatusCode == http.StatusNotFound {
					return noteSaveFailedMsg{err: errNoteDeleted}
				}
				return noteSaveFailedMsg{err: fmt.Errorf("could not load the latest version. Your draft is still open (%w)", err)}
			}
			if latest.DeletedAt != nil {
				return noteSaveFailedMsg{err: errNoteDeleted}
			}
			if latest.Kind != models.KindNote {
				return noteSaveFailedMsg{err: errNoteConverted}
			}
			if latest.ID != id {
				return noteSaveFailedMsg{err: errors.New("could not load the selected note. Your draft is still open")}
			}
			return noteSaveFailedMsg{latest: latest}
		default:
			return noteSaveFailedMsg{err: err}
		}
	}
}

func (m Model) updateNoteConflict(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		m.detailScroll = max(0, m.detailScroll-1)
	case "down", "j":
		preview := m
		preview.detailSnippet = m.noteConflict
		m.detailScroll = min(m.detailScroll+1, preview.calculateMaxScroll())
	case "esc":
		m.mode = ViewEdit
	case "enter":
		previous, latest := m.editSnippet, m.noteConflict
		// Match the web editor: newer metadata takes precedence over stale edits.
		if latest.Title != previous.Title {
			m.inputs[0].SetValue(latest.Title)
		}
		if latest.Language != previous.Language {
			m.inputs[1].SetValue(latest.Language)
		}
		if tags := snippetTags(latest.Tags); tags != snippetTags(previous.Tags) {
			m.inputs[2].CharLimit = max(m.inputs[2].CharLimit, utf8.RuneCountInString(tags))
			m.inputs[2].SetValue(tags)
		}
		m.editSnippet = latest
		m.noteConflict = nil
		m.mode = ViewEdit
		m.message = "Draft kept. Ctrl+S saves against the reviewed revision."
	}
	return m, nil
}

func snippetTags(tags []api.Tag) string {
	names := make([]string, len(tags))
	for i, tag := range tags {
		names[i] = tag.Name
	}
	return strings.Join(names, ", ")
}
