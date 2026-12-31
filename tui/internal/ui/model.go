package ui

import (
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/MohamedElashri/snipo/tui/internal/clipboard"

	"github.com/MohamedElashri/snipo/pkg/models"
	"github.com/MohamedElashri/snipo/tui/internal/api"
	"github.com/MohamedElashri/snipo/tui/internal/config"
	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
)

type ViewMode int

const (
	ViewList ViewMode = iota
	ViewDetail
	ViewCreate
	ViewEdit
	ViewSearch
	ViewSettings
	ViewHelp
	ViewTemplatePicker
	ViewTemplatePreset
	ViewTemplateFields
	ViewNoteConflict
)

type Model struct {
	client         *api.Client
	config         *config.Config
	mode           ViewMode
	helpReturnMode ViewMode
	width          int
	height         int
	err            error
	message        string

	snippets    []api.Snippet
	selectedIdx int
	currentPage int
	totalPages  int
	searchQuery string
	filterTags  []int
	libraryKind string

	noteForm     bool
	notePreview  bool
	noteSaving   bool
	noteConflict *api.Snippet

	detailSnippet    *api.Snippet
	detailScroll     int
	selectedFileIdx  int
	pendingOpen      *snippetOpenRequest
	pendingFavorites map[string]bool // An entry means a request is active. Its value marks a queued toggle.

	editSnippet *api.Snippet
	editFileIdx int

	tags    []api.Tag
	folders []api.Folder

	inputs       []textinput.Model
	textarea     textarea.Model
	focusedInput int
	formData     map[string]interface{}

	// Allowed snippet languages fetched dynamically from backend
	allowedLanguages []string

	templates templateWorkflow

	quitting bool
}

type errMsg struct{ err error }
type successMsg struct {
	message  string
	noteSave bool
}
type copyResultMsg struct {
	message string
	err     error
}
type snippetsLoadedMsg struct {
	kind       string
	snippets   []api.Snippet
	pagination *api.Pagination
}
type snippetOpenRequest struct {
	id   string
	edit bool
}
type snippetLoadedMsg struct {
	request *snippetOpenRequest
	snippet *api.Snippet
	err     error
}
type favoriteChangedMsg struct {
	client   *api.Client
	id       string
	favorite bool
	err      error
}
type tagsLoadedMsg struct{ tags []api.Tag }
type foldersLoadedMsg struct{ folders []api.Folder }
type languagesLoadedMsg struct{ languages []string }

func (e errMsg) Error() string { return e.err.Error() }

func NewModel(cfg *config.Config) Model {
	client := api.NewClient(cfg.ServerURL, cfg.APIKey)

	return Model{
		client:           client,
		config:           cfg,
		mode:             ViewList,
		libraryKind:      "all",
		snippets:         []api.Snippet{},
		allowedLanguages: []string{},
		currentPage:      1,
		formData:         make(map[string]interface{}),
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		m.loadLibrary(1),
		loadTags(m.client),
		loadFolders(m.client),
		loadLanguages(m.client),
	)
}

func (m Model) loadLibrary(page int) tea.Cmd {
	return func() tea.Msg {
		snippets, pagination, err := m.client.ListSnippets(page, 20, m.searchQuery, m.filterTags, nil, "", nil, nil, m.libraryKind)
		if err != nil {
			return errMsg{err}
		}
		return snippetsLoadedMsg{snippets: snippets, pagination: pagination, kind: m.libraryKind}
	}
}

func (m Model) openSnippet(id string, edit bool) (Model, tea.Cmd) {
	request := &snippetOpenRequest{id: id, edit: edit}
	client := m.client
	m.pendingOpen = request
	m.detailSnippet = nil
	if !edit {
		m.mode = ViewDetail
	}
	return m, func() tea.Msg {
		snippet, err := client.GetSnippet(id)
		return snippetLoadedMsg{request: request, snippet: snippet, err: err}
	}
}

func loadTags(client *api.Client) tea.Cmd {
	return func() tea.Msg {
		tags, err := client.ListTags()
		if err != nil {
			return errMsg{err}
		}
		return tagsLoadedMsg{tags: tags}
	}
}

func loadFolders(client *api.Client) tea.Cmd {
	return func() tea.Msg {
		folders, err := client.ListFolders()
		if err != nil {
			return errMsg{err}
		}
		return foldersLoadedMsg{folders: folders}
	}
}

func loadLanguages(client *api.Client) tea.Cmd {
	return func() tea.Msg {
		langs, err := client.GetLanguages()
		if err != nil {
			return errMsg{err}
		}
		return languagesLoadedMsg{languages: langs}
	}
}

func createSnippet(client *api.Client, input api.SnippetInput) tea.Cmd {
	return func() tea.Msg {
		snippet, err := client.CreateSnippet(input)
		if err != nil {
			return errMsg{err}
		}
		return successMsg{message: fmt.Sprintf("Created %s: %s", itemLabel(input.Kind), snippet.Title)}
	}
}

func updateSnippet(client *api.Client, id string, input api.SnippetInput) tea.Cmd {
	return func() tea.Msg {
		snippet, err := client.UpdateSnippet(id, input)
		if err != nil {
			return errMsg{err}
		}
		return successMsg{message: fmt.Sprintf("Updated %s: %s", itemLabel(input.Kind), snippet.Title)}
	}
}

func deleteSnippet(client *api.Client, id string) tea.Cmd {
	return func() tea.Msg {
		err := client.DeleteSnippet(id)
		if err != nil {
			return errMsg{err}
		}
		return successMsg{message: "Snippet deleted successfully"}
	}
}

func toggleFavorite(client *api.Client, id string) tea.Cmd {
	return func() tea.Msg {
		snippet, err := client.ToggleFavorite(id)
		result := favoriteChangedMsg{client: client, id: id, err: err}
		if err != nil {
			return result
		}
		if snippet == nil || snippet.ID != id {
			result.err = fmt.Errorf("could not update the selected favorite")
			return result
		}
		result.favorite = snippet.IsFavorite
		return result
	}
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if next, cmd, handled := m.updateTemplateMessage(msg); handled {
		return next, cmd
	}
	var cmds []tea.Cmd

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height

		// Update textarea dimensions dynamically if in form mode
		if m.mode == ViewCreate || m.mode == ViewEdit {
			m.textarea.SetWidth(m.width - 8)
			textAreaHeight := m.height - 11
			if textAreaHeight < 10 {
				textAreaHeight = 10
			}
			if m.mode == ViewCreate && m.templates.draft != nil {
				textAreaHeight = max(3, m.height-templateDraftFormRows)
			}
			m.textarea.SetHeight(textAreaHeight)
		}
		if m.mode == ViewTemplateFields {
			m.templates.value.SetWidth(max(18, m.width-10))
		}

	case tea.MouseMsg:
		// Handle mouse events for scrolling
		switch m.mode {
		case ViewDetail:
			return m.handleMouseDetail(msg)
		case ViewList:
			return m.handleMouseList(msg)
		}

	case tea.KeyMsg:
		switch msg.String() {
		case "ctrl+c":
			m.quitting = true
			return m, tea.Quit

		case "esc":
			if m.mode == ViewHelp {
				m.mode = m.helpReturnMode
				return m, nil
			}
		case "q":
			if m.mode == ViewList || m.mode == ViewDetail || m.mode == ViewHelp {
				m.quitting = true
				return m, tea.Quit
			}

		case "?":
			if m.mode != ViewList && m.mode != ViewDetail && m.mode != ViewHelp {
				break
			}
			if m.mode != ViewHelp {
				if m.mode == ViewList {
					m.pendingOpen = nil
				}
				m.helpReturnMode = m.mode
				m.mode = ViewHelp
			} else {
				m.mode = m.helpReturnMode
			}
			return m, nil
		}

		switch m.mode {
		case ViewList:
			return m.updateList(msg)
		case ViewDetail:
			return m.updateDetail(msg)
		case ViewNoteConflict:
			return m.updateNoteConflict(msg)
		case ViewCreate, ViewEdit:
			if next, cmd, handled := m.updateTemplateDraftKey(msg); handled {
				return next, cmd
			}
			return m.updateForm(msg)
		case ViewTemplatePicker, ViewTemplatePreset, ViewTemplateFields:
			return m.updateTemplateKey(msg)
		case ViewSearch:
			return m.updateSearch(msg)
		case ViewSettings:
			return m.updateSettings(msg)
		case ViewHelp:
			return m, nil
		}

	case languagesLoadedMsg:
		m.allowedLanguages = msg.languages
		// If edit/create form is already open, update suggestions immediately
		if (m.mode == ViewCreate || m.mode == ViewEdit) && len(m.inputs) > 1 {
			m.inputs[1].ShowSuggestions = true
			m.inputs[1].SetSuggestions(m.formLanguages())
		}

	case snippetsLoadedMsg:
		if msg.kind != "" && msg.kind != m.libraryKind {
			return m, nil
		}
		m.snippets = msg.snippets
		if msg.pagination != nil {
			m.currentPage = msg.pagination.Page
			m.totalPages = msg.pagination.TotalPages
		}
		if len(m.snippets) == 0 && m.currentPage > 1 {
			m.currentPage--
			return m, m.loadLibrary(m.currentPage)
		}
		m.selectedIdx = 0
		if m.mode == ViewList {
			m.err = nil
			m.detailSnippet = nil
		}

	case snippetLoadedMsg:
		if msg.request == nil || msg.request != m.pendingOpen {
			return m, nil
		}
		m.pendingOpen = nil
		m.err = msg.err
		if msg.err != nil {
			return m, nil
		}
		if msg.snippet == nil || msg.snippet.ID != msg.request.id {
			m.err = fmt.Errorf("could not load the selected item")
			return m, nil
		}
		m.detailSnippet = msg.snippet
		m.detailScroll = 0    // Reset scroll when loading new snippet
		m.selectedFileIdx = 0 // Reset file selection
		if msg.request.edit {
			m.mode = ViewEdit
			m.initEditForm(m.detailSnippet)
		}

	case favoriteChangedMsg:
		queued, active := m.pendingFavorites[msg.id]
		if msg.client != m.client || !active {
			return m, nil
		}
		delete(m.pendingFavorites, msg.id)
		if m.mode == ViewList {
			m.err = msg.err
		}
		if msg.err != nil {
			return m, nil
		}
		for i := range m.snippets {
			if m.snippets[i].ID == msg.id {
				m.snippets[i].IsFavorite = msg.favorite
				break
			}
		}
		if (m.mode == ViewDetail || m.mode == ViewHelp && m.helpReturnMode == ViewDetail) &&
			m.detailSnippet != nil && m.detailSnippet.ID == msg.id {
			detail := *m.detailSnippet
			detail.IsFavorite = msg.favorite
			m.detailSnippet = &detail
		}
		if queued {
			m.pendingFavorites[msg.id] = false
			return m, toggleFavorite(m.client, msg.id)
		}

	case tagsLoadedMsg:
		m.tags = msg.tags

	case editorFinishedMsg:
		if msg.err != nil {
			m.err = fmt.Errorf("editor error: %w", msg.err)
		} else {
			m.textarea.SetValue(msg.content)
		}

	case foldersLoadedMsg:
		m.folders = msg.folders
		if m.templates.draft != nil {
			m.showTemplateFolder()
		}

	case successMsg:
		if !msg.noteSave && m.noteForm && (m.mode == ViewEdit || m.mode == ViewNoteConflict) {
			return m, m.loadLibrary(m.currentPage)
		}
		m.err = nil
		m.message = msg.message
		m.notePreview = false
		m.noteSaving = false
		m.noteConflict = nil
		m.editSnippet = nil
		m.pendingOpen = nil
		m.mode = ViewList
		cmds = append(cmds, m.loadLibrary(m.currentPage))

	case noteSaveFailedMsg:
		if !m.noteSaving {
			return m, nil
		}
		m.noteSaving = false
		m.err = msg.err
		if msg.latest != nil {
			m.noteConflict = msg.latest
			m.mode = ViewNoteConflict
			m.detailScroll = 0
		}

	case copyResultMsg:
		if msg.err != nil {
			m.err = msg.err
		} else {
			m.message = msg.message
			m.err = nil
		}

	case errMsg:
		m.err = msg.err
	}

	return m, tea.Batch(cmds...)
}

func (m Model) updateList(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.selectedIdx > 0 {
			m.selectedIdx--
		}

	case "down", "j":
		if m.selectedIdx < len(m.snippets)-1 {
			m.selectedIdx++
		}

	case "s":
		m.pendingOpen = nil
		m.mode = ViewSettings
		m.initSettingsForm()
		return m, nil

	case "enter":
		if len(m.snippets) > 0 {
			return m.openSnippet(m.snippets[m.selectedIdx].ID, false)
		}

	case "e":
		if len(m.snippets) > 0 {
			return m.openSnippet(m.snippets[m.selectedIdx].ID, true)
		}

	case "esc":
		m.pendingOpen = nil

	case "/":
		m.pendingOpen = nil
		m.mode = ViewSearch
		m.initSearchForm()

	case "r":
		m.pendingOpen = nil
		return m, m.loadLibrary(m.currentPage)

	case "right", "l":
		if m.currentPage < m.totalPages {
			m.pendingOpen = nil
			m.currentPage++
			return m, m.loadLibrary(m.currentPage)
		}

	case "left", "h":
		if m.currentPage > 1 {
			m.pendingOpen = nil
			m.currentPage--
			return m, m.loadLibrary(m.currentPage)
		}

	case "t":
		m.pendingOpen = nil
		return m.openTemplatePicker()
	case "tab":
		m.pendingOpen = nil
		switch m.libraryKind {
		case "all":
			m.libraryKind = models.KindSnippet
		case models.KindSnippet:
			m.libraryKind = models.KindNote
		default:
			m.libraryKind = "all"
		}
		m.currentPage = 1
		m.snippets = nil
		return m, m.loadLibrary(1)

	case "n", "N":
		m.pendingOpen = nil
		m.mode = ViewCreate
		m.noteForm = msg.String() == "N" || m.libraryKind == models.KindNote
		m.initCreateForm()
		if m.noteForm {
			m.initNoteFields()
			m.inputs[1].SetValue("markdown")
		}
		return m, nil

	case "f":
		if len(m.snippets) > 0 {
			id := m.snippets[m.selectedIdx].ID
			if queued, active := m.pendingFavorites[id]; active {
				m.pendingFavorites[id] = !queued
				return m, nil
			}
			if m.pendingFavorites == nil {
				m.pendingFavorites = make(map[string]bool)
			}
			m.pendingFavorites[id] = false
			return m, toggleFavorite(m.client, id)
		}

	case "d", "x":
		if len(m.snippets) > 0 {
			return m, deleteSnippet(m.client, m.snippets[m.selectedIdx].ID)
		}
	}

	return m, nil
}

func (m Model) handleMouseDetail(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		// Scroll up
		if m.detailScroll > 0 {
			m.detailScroll--
		}
	case tea.MouseButtonWheelDown:
		// Scroll down
		maxScroll := m.calculateMaxScroll()
		if m.detailScroll < maxScroll {
			m.detailScroll++
		}
	}
	return m, nil
}

func (m Model) handleMouseList(msg tea.MouseMsg) (tea.Model, tea.Cmd) {
	switch msg.Button {
	case tea.MouseButtonWheelUp:
		// Scroll up in list
		if m.selectedIdx > 0 {
			m.selectedIdx--
		}
	case tea.MouseButtonWheelDown:
		// Scroll down in list
		if m.selectedIdx < len(m.snippets)-1 {
			m.selectedIdx++
		}
	}
	return m, nil
}

func (m Model) calculateMaxScroll() int {
	if m.detailSnippet == nil {
		return 0
	}
	lines, _ := m.detailLines()
	return max(0, len(lines)-m.detailHeight())
}

func (m Model) detailLines() ([]string, int) {
	item := m.detailSnippet
	if item.Kind == models.KindNote {
		width := max(12, m.width-8)
		content := terminalText(item.Content)
		if item.Language == "markdown" {
			content = RenderMarkdown(item.Content, width)
		}
		return strings.Split(wrapContent(content, width-4), "\n"), width - 4
	}

	content, language, filename := item.Content, item.Language, ""
	if m.selectedFileIdx >= 0 && m.selectedFileIdx < len(item.Files) {
		file := item.Files[m.selectedFileIdx]
		content, filename = file.Content, file.Filename
		if detected := GetLanguageFromFilename(filename); detected != "" {
			language = detected
		}
	}
	width := max(40, m.width-8)
	return strings.Split(wrapContent(RenderContent(content, language, filename, width), width-4), "\n"), width - 4
}

func (m Model) detailHeight() int {
	if m.detailSnippet.Kind == models.KindNote {
		return max(5, m.height-12)
	}
	return max(5, m.height-16)
}

func (m Model) updateDetail(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "backspace":
		m.mode = ViewList
		m.pendingOpen = nil
		m.detailSnippet = nil
		m.detailScroll = 0

	case "up", "k":
		if m.detailScroll > 0 {
			m.detailScroll--
		}

	case "down", "j":
		// Calculate max scroll to prevent scrolling beyond content
		maxScroll := m.calculateMaxScroll()
		if m.detailScroll < maxScroll {
			m.detailScroll++
		}

	case "left", "h":
		if m.detailSnippet != nil && len(m.detailSnippet.Files) > 1 {
			if m.selectedFileIdx > 0 {
				m.selectedFileIdx--
				m.detailScroll = 0
			}
		}

	case "right", "l":
		if m.detailSnippet != nil && len(m.detailSnippet.Files) > 1 {
			if m.selectedFileIdx < len(m.detailSnippet.Files)-1 {
				m.selectedFileIdx++
				m.detailScroll = 0
			}
		}

	case "c":
		if m.detailSnippet != nil {
			content := m.detailSnippet.Content
			if m.detailSnippet.Kind != models.KindNote && m.selectedFileIdx >= 0 && m.selectedFileIdx < len(m.detailSnippet.Files) {
				content = m.detailSnippet.Files[m.selectedFileIdx].Content
			}
			return m, copyToClipboard(content)
		}

	case "e":
		if m.detailSnippet != nil {
			m.mode = ViewEdit
			m.initEditForm(m.detailSnippet)
			return m, nil
		}
	}

	return m, nil
}

func (m *Model) initCreateForm() {
	m.notePreview = false
	m.inputs = make([]textinput.Model, 4)

	m.inputs[0] = textinput.New()
	m.inputs[0].Prompt = "Title:       "
	m.inputs[0].Placeholder = "Snippet Title"
	m.inputs[0].Focus()
	m.inputs[0].CharLimit = 200
	m.inputs[0].PromptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true).Padding(0, 1) // Cyan + Bold

	m.inputs[1] = textinput.New()
	m.inputs[1].Prompt = "Language:    "
	m.inputs[1].Placeholder = "Language (e.g., go, python)"
	m.inputs[1].CharLimit = 50
	m.inputs[1].ShowSuggestions = true
	m.inputs[1].SetSuggestions(m.formLanguages())
	m.inputs[1].PromptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("5")).Padding(0, 1) // Magenta

	m.inputs[2] = textinput.New()
	m.inputs[2].Prompt = "Tags:        "
	m.inputs[2].Placeholder = "Tags (comma-separated, e.g., web, backend, auth)"
	m.inputs[2].CharLimit = 200
	m.inputs[2].ShowSuggestions = true
	m.inputs[2].PromptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Padding(0, 1) // Green

	m.inputs[3] = textinput.New()
	m.inputs[3].Prompt = "Description: "
	m.inputs[3].Placeholder = "Description (optional)"
	m.inputs[3].CharLimit = 1000
	m.inputs[3].PromptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("3")).Padding(0, 1) // Yellow

	m.textarea = textarea.New()
	m.textarea.MaxHeight = 0 // Viewport height must not limit the number of code lines.
	m.textarea.Placeholder = "Snippet content..."
	m.textarea.SetWidth(m.width - 8)
	textAreaHeight := m.height - 11
	if textAreaHeight < 10 {
		textAreaHeight = 10
	}
	m.textarea.SetHeight(textAreaHeight)

	// Custom line numbers with vertical separator
	m.textarea.ShowLineNumbers = false
	m.textarea.Prompt = ""
	m.textarea.SetPromptFunc(6, func(lineIdx int) string {
		lineNum := fmt.Sprintf("%3d │ ", lineIdx+1)
		if lineIdx == m.textarea.Line() {
			return lipgloss.NewStyle().Foreground(lipgloss.Color("7")).Render(lineNum)
		}
		return dimmedStyle.Render(lineNum)
	})

	m.focusedInput = 0
	m.formData = make(map[string]interface{})
}

func (m *Model) initEditForm(snippet *api.Snippet) {
	m.notePreview = false
	m.noteConflict = nil
	m.noteForm = snippet.Kind == models.KindNote
	m.editSnippet = snippet
	m.editFileIdx = -1
	m.inputs = make([]textinput.Model, 4)

	m.inputs[0] = textinput.New()
	m.inputs[0].Prompt = "Title:       "
	m.inputs[0].Placeholder = "Snippet Title"
	m.inputs[0].SetValue(snippet.Title)
	m.inputs[0].Focus()
	m.inputs[0].CharLimit = 200
	m.inputs[0].PromptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("6")).Bold(true).Padding(0, 1) // Cyan + Bold

	m.inputs[1] = textinput.New()
	m.inputs[1].Prompt = "Language:    "
	m.inputs[1].Placeholder = "Language"
	language := snippet.Language
	content := snippet.Content
	if !m.noteForm && m.selectedFileIdx >= 0 && m.selectedFileIdx < len(snippet.Files) {
		m.editFileIdx = m.selectedFileIdx
		language = snippet.Files[m.editFileIdx].Language
		content = snippet.Files[m.editFileIdx].Content
	}
	m.inputs[1].SetValue(language)
	m.inputs[1].CharLimit = 50
	m.inputs[1].ShowSuggestions = true
	m.inputs[1].SetSuggestions(m.formLanguages())
	m.inputs[1].PromptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("5")).Padding(0, 1) // Magenta

	m.inputs[2] = textinput.New()
	m.inputs[2].Prompt = "Tags:        "
	m.inputs[2].Placeholder = "Tags (comma-separated, e.g., web, backend, auth)"
	m.inputs[2].SetValue(snippetTags(snippet.Tags))
	m.inputs[2].CharLimit = 200
	m.inputs[2].ShowSuggestions = true
	m.inputs[2].PromptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("2")).Padding(0, 1) // Green

	m.inputs[3] = textinput.New()
	m.inputs[3].Prompt = "Description: "
	m.inputs[3].Placeholder = "Description"
	m.inputs[3].SetValue(snippet.Description)
	m.inputs[3].CharLimit = 1000
	m.inputs[3].PromptStyle = lipgloss.NewStyle().Foreground(lipgloss.Color("3")).Padding(0, 1) // Yellow

	m.textarea = textarea.New()
	m.textarea.MaxHeight = 0 // Viewport height must not limit the number of code lines.
	m.textarea.Placeholder = "Snippet content..."
	m.textarea.SetValue(content)
	m.textarea.SetWidth(m.width - 8)
	textAreaHeight := m.height - 11
	if textAreaHeight < 10 {
		textAreaHeight = 10
	}
	m.textarea.SetHeight(textAreaHeight)

	// Custom line numbers with vertical separator
	m.textarea.ShowLineNumbers = false
	m.textarea.Prompt = ""
	m.textarea.SetPromptFunc(6, func(lineIdx int) string {
		lineNum := fmt.Sprintf("%3d │ ", lineIdx+1)
		if lineIdx == m.textarea.Line() {
			return lipgloss.NewStyle().Foreground(lipgloss.Color("7")).Render(lineNum)
		}
		return dimmedStyle.Render(lineNum)
	})

	m.focusedInput = 0
	m.formData = make(map[string]interface{})
	if m.noteForm {
		m.initNoteFields()
	}

}

func (m *Model) initSearchForm() {
	m.inputs = make([]textinput.Model, 1)

	m.inputs[0] = textinput.New()
	m.inputs[0].Placeholder = "Search " + strings.ToLower(m.libraryLabel()) + "…"
	m.inputs[0].Focus()
	m.inputs[0].CharLimit = 200

	m.focusedInput = 0
}

func (m *Model) initSettingsForm() {
	m.inputs = make([]textinput.Model, 2)

	m.inputs[0] = textinput.New()
	m.inputs[0].Placeholder = "Server URL"
	m.inputs[0].SetValue(m.config.ServerURL)
	m.inputs[0].Focus()
	m.inputs[0].CharLimit = 200

	m.inputs[1] = textinput.New()
	m.inputs[1].Placeholder = "API Key"
	m.inputs[1].SetValue(m.config.APIKey)
	m.inputs[1].CharLimit = 200
	m.inputs[1].EchoMode = textinput.EchoPassword
	m.inputs[1].EchoCharacter = '•'

	m.focusedInput = 0
}

func (m Model) updateForm(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.noteSaving {
		return m, nil
	}
	var cmds []tea.Cmd

	if m.notePreview {
		switch msg.String() {
		case "esc", "f2":
			m.notePreview = false
		case "up", "k":
			m.detailScroll = max(0, m.detailScroll-1)
		case "down", "j":
			m.detailScroll = min(m.detailScroll+1, m.noteDraftPreview().calculateMaxScroll())
		case "ctrl+s":
			m.notePreview = false
			return m.submitForm()
		}
		return m, nil
	}

	switch msg.String() {
	case "f2":
		if m.noteForm && strings.ToLower(strings.TrimSpace(m.inputs[1].Value())) == "markdown" {
			m.notePreview = true
			m.detailScroll = 0
		}
		return m, nil
	case "esc":
		m.mode = ViewList
		m.err = nil
		m.message = ""
		m.noteConflict = nil
		m.editSnippet = nil
		return m, nil

	case "ctrl+e":
		return m.openEditor()

	case "up", "down":
		// Handle up/down arrow cycling for the Language field like a proper select dropdown
		if languages := m.formLanguages(); m.focusedInput == 1 && len(languages) > 0 {
			currentVal := m.inputs[1].Value()
			idx := -1
			for i, l := range languages {
				if l == currentVal {
					idx = i
					break
				}
			}

			if msg.String() == "down" {
				idx++
				if idx >= len(languages) {
					idx = 0
				}
			} else {
				idx--
				if idx < 0 {
					idx = len(languages) - 1
				}
			}
			m.inputs[1].SetValue(languages[idx])
			m.inputs[1].SetCursor(len(languages[idx]))

			// Clear any previous language validation error since we just selected a valid one
			if m.err != nil && strings.Contains(m.err.Error(), "Invalid language") {
				m.err = nil
			}
			return m, nil
		}

	case "tab", "shift+tab":
		// Auto-complete suggestion if present instead of switching inputs
		if msg.String() == "tab" && m.focusedInput == 1 {
			if suggestion := m.inputs[1].CurrentSuggestion(); suggestion != "" && m.inputs[1].Value() != suggestion {
				m.inputs[1].SetValue(suggestion)
				m.inputs[1].SetCursor(len(suggestion))
				return m, nil
			}
		}

		// Validate language field upon exit
		if m.focusedInput == 1 {
			if err := m.validateLanguage(); err != nil {
				m.err = err
			} else {
				m.err = nil
			}
		}

		if msg.String() == "tab" {
			m.focusedInput++
		} else {
			m.focusedInput--
		}

		numInputs := len(m.inputs) + 1 // +1 for textarea
		if m.focusedInput >= numInputs {
			m.focusedInput = 0
		} else if m.focusedInput < 0 {
			m.focusedInput = numInputs - 1
		}

		for i := range m.inputs {
			// Base colors for prompts to make them distinct
			var baseColor lipgloss.Color
			switch i {
			case 0:
				baseColor = lipgloss.Color("6") // Cyan for Title
			case 1:
				baseColor = lipgloss.Color("5") // Magenta for Language
			case 2:
				baseColor = lipgloss.Color("2") // Green for Tags
			case 3:
				baseColor = lipgloss.Color("3") // Yellow for Description
			default:
				baseColor = lipgloss.Color("7") // Default White
			}

			if i == m.focusedInput {
				m.inputs[i].Focus()
				m.inputs[i].TextStyle = focusedInputStyle
				m.inputs[i].PromptStyle = lipgloss.NewStyle().Foreground(baseColor).Bold(true).Padding(0, 1)
			} else {
				m.inputs[i].Blur()
				m.inputs[i].TextStyle = inputStyle
				m.inputs[i].PromptStyle = lipgloss.NewStyle().Foreground(baseColor).Padding(0, 1)
			}
		}

		if m.focusedInput == len(m.inputs) {
			m.textarea.Focus()
		} else {
			m.textarea.Blur()
		}

		return m, nil

	case "ctrl+s":
		return m.submitForm()
	}

	if m.focusedInput < len(m.inputs) {
		var cmd tea.Cmd
		m.inputs[m.focusedInput], cmd = m.inputs[m.focusedInput].Update(msg)
		cmds = append(cmds, cmd)

		// Dynamically update tag autocomplete suggestions if typing in the tags field
		if m.focusedInput == 2 {
			m.updateTagSuggestions()
		}
	} else {
		var cmd tea.Cmd
		m.textarea, cmd = m.textarea.Update(msg)
		cmds = append(cmds, cmd)
	}

	return m, tea.Batch(cmds...)
}

type editorFinishedMsg struct {
	err     error
	content string
}

func (m Model) openEditor() (tea.Model, tea.Cmd) {
	editor := os.Getenv("EDITOR")
	if editor == "" {
		editor = "vim"
	}

	ext := ".txt"
	if len(m.inputs) > 1 {
		lang := strings.TrimSpace(m.inputs[1].Value())
		ext = GetExtensionFromLanguage(lang)
	}

	tempFile, err := os.CreateTemp("", "snippy-*"+ext)
	if err != nil {
		m.err = fmt.Errorf("could not create temp file: %w", err)
		return m, nil
	}

	_, err = tempFile.WriteString(m.textarea.Value())
	if err != nil {
		m.err = fmt.Errorf("could not write to temp file: %w", err)
		_ = os.Remove(tempFile.Name())
		return m, nil
	}
	if err := tempFile.Close(); err != nil {
		m.err = fmt.Errorf("could not close temp file: %w", err)
		_ = os.Remove(tempFile.Name())
		return m, nil
	}

	cmd := exec.Command(editor, tempFile.Name())

	return m, tea.ExecProcess(cmd, func(err error) tea.Msg {
		defer func() {
			_ = os.Remove(tempFile.Name())
		}()

		if err != nil {
			return editorFinishedMsg{err: err}
		}

		content, err := os.ReadFile(tempFile.Name())
		if err != nil {
			return editorFinishedMsg{err: err}
		}

		return editorFinishedMsg{content: string(content)}
	})
}

// validateLanguage ensures the inputted language exactly matches the strictly supported backend list.
// It explicitly rejects comma-separated values unless supported by the backend.
func (m *Model) validateLanguage() error {
	language := strings.ToLower(strings.TrimSpace(m.inputs[1].Value()))
	if m.noteForm && !models.IsNoteFormat(language) {
		return fmt.Errorf("choose Markdown or Plain Text for a note")
	}
	if language == "" {
		return nil // Server handles defaulting to plaintext
	}

	validLang := false
	for _, l := range m.formLanguages() {
		if l == language {
			validLang = true
			break
		}
	}

	if !validLang {
		return fmt.Errorf("invalid language '%s': please enter precisely one valid language (comma-separated or unsupported languages are not allowed)", language)
	}

	return nil
}

// updateTagSuggestions dynamically recalculates autocomplete suggestions for the Tags field
// to support comma-separated multi-tag inputs against the existing backend tags list.
func (m *Model) updateTagSuggestions() {
	if len(m.inputs) <= 2 || len(m.tags) == 0 {
		return
	}

	val := m.inputs[2].Value()

	lastCommaIdx := strings.LastIndex(val, ",")
	prefix := ""
	var currentTerm string

	if lastCommaIdx != -1 {
		prefix = val[:lastCommaIdx+1]
		currentTerm = strings.TrimSpace(val[lastCommaIdx+1:])
	} else {
		currentTerm = strings.TrimSpace(val)
	}

	var suggestions []string
	if currentTerm != "" {
		for _, t := range m.tags {
			if strings.HasPrefix(strings.ToLower(t.Name), strings.ToLower(currentTerm)) {
				suggestions = append(suggestions, prefix+" "+t.Name)
			}
		}
	} else {
		for _, t := range m.tags {
			if prefix != "" {
				suggestions = append(suggestions, prefix+" "+t.Name)
			} else {
				suggestions = append(suggestions, t.Name)
			}
		}
	}

	m.inputs[2].SetSuggestions(suggestions)
}

func (m Model) submitForm() (tea.Model, tea.Cmd) {
	m.err = nil
	m.message = ""
	if m.noteConflict != nil {
		m.mode = ViewNoteConflict
		m.detailScroll = 0
		return m, nil
	}

	if len(m.inputs) < 2 {
		return m, nil
	}

	title := strings.TrimSpace(m.inputs[0].Value())
	language := strings.ToLower(strings.TrimSpace(m.inputs[1].Value()))
	tagsRaw := strings.TrimSpace(m.inputs[2].Value())
	description := ""
	if len(m.inputs) > 3 {
		description = strings.TrimSpace(m.inputs[3].Value())
	} else if m.mode == ViewEdit && m.editSnippet != nil {
		description = m.editSnippet.Description
	}

	// Parse CSV tags
	var finalTags []string
	if tagsRaw != "" {
		parts := strings.Split(tagsRaw, ",")
		for _, part := range parts {
			cleaned := strings.TrimSpace(part)
			if cleaned != "" {
				finalTags = append(finalTags, cleaned)
			}
		}
	}

	content := m.textarea.Value()
	if title == "" && m.noteForm {
		for _, line := range strings.Split(content, "\n") {
			line = strings.TrimSpace(line)
			if language == "markdown" {
				line = strings.TrimSpace(strings.TrimLeft(line, "#"))
			}
			if line != "" {
				runes := []rune(line)
				title = string(runes[:min(len(runes), 200)])
				break
			}
		}
	}
	if title == "" {
		m.err = fmt.Errorf("title cannot be empty")
		return m, nil
	}

	if language != "" {
		if err := m.validateLanguage(); err != nil {
			m.err = err
			return m, nil
		}
	}

	input := api.SnippetInput{
		Title:       title,
		Description: description,
		Language:    language,
		Content:     content,
		IsPublic:    false,
		Tags:        finalTags,
	}

	if m.noteForm {
		input.Kind = models.KindNote
	}
	if m.mode == ViewCreate {
		if m.templates.draft != nil {
			return m.submitTemplateDraft(input)
		}
		return m, createSnippet(m.client, input)
	} else if m.mode == ViewEdit && m.editSnippet != nil {
		item := m.editSnippet
		input.IsPublic = item.IsPublic
		input.IsArchived = item.IsArchived
		input.ExpiresAt = item.ExpiresAt
		if len(item.Folders) > 0 {
			input.FolderID = &item.Folders[0].ID
		}
		if m.noteForm {
			input.Revision = &item.Revision
			m.noteSaving = true
			return m, saveNote(m.client, item.ID, input)
		}
		if m.editFileIdx > 0 {
			input.Content, input.Language = item.Content, item.Language
		}
		// Edit the selected file and preserve every other file.
		for i, file := range item.Files {
			fileInput := api.FileInput{ID: file.ID, Filename: file.Filename, Content: file.Content, Language: file.Language}
			if i == m.editFileIdx {
				fileInput.Content = content
				fileInput.Language = language
			}
			input.Files = append(input.Files, fileInput)
		}
		return m, updateSnippet(m.client, item.ID, input)
	}

	return m, nil
}

func (m Model) updateSearch(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg.String() {
	case "esc":
		m.mode = ViewList
		m.err = nil
		m.message = ""
		return m, nil

	case "enter":
		m.searchQuery = strings.TrimSpace(m.inputs[0].Value())
		m.mode = ViewList
		m.currentPage = 1
		return m, m.loadLibrary(1)
	}

	m.inputs[0], cmd = m.inputs[0].Update(msg)
	return m, cmd
}

func (m Model) updateSettings(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd

	switch msg.String() {
	case "esc":
		m.mode = ViewList
		m.err = nil
		m.message = ""
		return m, nil

	case "tab", "shift+tab":
		if msg.String() == "tab" {
			m.focusedInput++
		} else {
			m.focusedInput--
		}

		if m.focusedInput >= len(m.inputs) {
			m.focusedInput = 0
		} else if m.focusedInput < 0 {
			m.focusedInput = len(m.inputs) - 1
		}

		for i := range m.inputs {
			if i == m.focusedInput {
				m.inputs[i].Focus()
			} else {
				m.inputs[i].Blur()
			}
		}

		return m, nil

	case "ctrl+s":
		return m.saveSettings()
	}

	m.inputs[m.focusedInput], cmd = m.inputs[m.focusedInput].Update(msg)
	return m, cmd
}

func (m Model) saveSettings() (tea.Model, tea.Cmd) {
	if len(m.inputs) < 2 {
		return m, nil
	}

	serverURL := strings.TrimSpace(m.inputs[0].Value())
	apiKey := strings.TrimSpace(m.inputs[1].Value())

	if serverURL == "" || apiKey == "" {
		m.err = fmt.Errorf("server URL and API key are required")
		return m, nil
	}
	if err := api.ValidateServerURL(serverURL); err != nil {
		m.err = err
		return m, nil
	}

	m.config.ServerURL = serverURL
	m.config.APIKey = apiKey

	if err := m.config.Save(); err != nil {
		m.err = fmt.Errorf("failed to save settings: %w", err)
		return m, nil
	}

	// Recreate client with new settings
	m.client = api.NewClient(m.config.ServerURL, m.config.APIKey)
	m.pendingFavorites = nil
	m.templates = templateWorkflow{}
	m.message = "Settings saved successfully"
	m.mode = ViewList

	return m, m.loadLibrary(1)
}

func copyToClipboard(content string) tea.Cmd {
	return func() tea.Msg {
		err := clipboard.WriteAll(content)
		if err != nil {
			return copyResultMsg{err: fmt.Errorf("failed to copy: %w", err)}
		}
		return copyResultMsg{message: "Content copied to clipboard!"}
	}
}

func (m Model) View() string {
	if m.quitting {
		return "Goodbye!\n"
	}

	var s strings.Builder

	// Only show header in list view, not in detail view
	if m.mode == ViewList || m.mode == ViewSearch || m.mode == ViewSettings || m.mode == ViewHelp {
		s.WriteString(titleStyle.Render("Snippy"))
		s.WriteString("\n")
		s.WriteString(subtitleStyle.Render(fmt.Sprintf("Connected to: %s", terminalText(m.config.ServerURL))))
		s.WriteString("\n\n")
	}

	// Only show global error if not in form modes (forms render their own inline errors)
	if m.err != nil && m.mode != ViewCreate && m.mode != ViewEdit {
		s.WriteString(errorStyle.Render(terminalText(fmt.Sprintf("Error: %s", m.err))))
		s.WriteString("\n\n")
	}

	if m.message != "" {
		s.WriteString(successStyle.Render(terminalText(m.message)))
		s.WriteString("\n\n")
	}

	switch m.mode {
	case ViewList:
		s.WriteString(m.viewList())
	case ViewDetail:
		s.WriteString(m.viewDetail())
	case ViewNoteConflict:
		m.detailSnippet = m.noteConflict
		s.WriteString(m.viewDetail())
	case ViewTemplatePicker, ViewTemplatePreset, ViewTemplateFields:
		s.WriteString(m.viewTemplates())
	case ViewCreate, ViewEdit:
		if m.notePreview {
			s.WriteString(m.noteDraftPreview().viewDetail())
		} else if m.mode == ViewCreate {
			s.WriteString(m.viewCreateForm())
		} else {
			s.WriteString(m.viewEditForm())
		}
	case ViewSearch:
		s.WriteString(m.viewSearchForm())
	case ViewHelp:
		s.WriteString(m.viewHelp())
	case ViewSettings:
		s.WriteString(m.viewSettings())
	}

	return terminalOutput(s.String(), true)
}

func (m Model) viewList() string {
	var s strings.Builder

	s.WriteString(headerStyle.Render(fmt.Sprintf("%s (Page %d/%d)", m.libraryLabel(), m.currentPage, m.totalPages)))
	s.WriteString("\n\n")

	if len(m.snippets) == 0 {
		if m.searchQuery != "" {
			s.WriteString(dimmedStyle.Render("No items found matching your search. Press 'r' to refresh or '/' to search again."))
		} else {
			s.WriteString(dimmedStyle.Render("No items found. Press 'r' to refresh."))
		}
		s.WriteString("\n")
	}

	for i, snippet := range m.snippets {
		cursor := "  "
		style := normalItemStyle
		if i == m.selectedIdx {
			cursor = "▶ "
			style = selectedItemStyle
		}

		favorite := ""
		if snippet.IsFavorite {
			favorite = favoriteStyle.Render("★ ")
		}

		tags := ""
		if len(snippet.Tags) > 0 {
			var tagStrs []string
			for _, tag := range snippet.Tags {
				tagStrs = append(tagStrs, tagStyle.Render(terminalText(tag.Name)))
			}
			tags = " " + strings.Join(tagStrs, "")
		}

		lang := ""
		if snippet.Kind == models.KindNote {
			lang = " " + dimmedStyle.Render("[Note]")
		} else if snippet.Language != "" {
			lang = " " + languageStyle.Render("["+terminalText(snippet.Language)+"]")
		}

		line := fmt.Sprintf("%s%s%s%s%s", cursor, favorite, terminalText(snippet.Title), lang, tags)
		s.WriteString(style.Render(line))
		s.WriteString("\n")
	}

	s.WriteString("\n")
	s.WriteString(helpStyle.Width(m.width).Render(renderHelpText("↑/k up • ↓/j down • ←/h prev page • →/l next page • enter view • e edit • n new • N new note • t template • tab switch library • / search • s settings • r refresh • q quit • ? help")))

	return s.String()
}

func (m Model) viewDetail() string {
	if m.detailSnippet == nil {
		return dimmedStyle.Render("Loading...")
	}

	var s strings.Builder

	// Show snippet title prominently
	favorite := ""
	if m.detailSnippet.IsFavorite {
		favorite = favoriteStyle.Render(" ★")
	}

	titlePrefix := "Snippy "
	if m.notePreview {
		titlePrefix = "Preview: "
	} else if m.mode == ViewNoteConflict {
		titlePrefix = "Latest saved note - "
	}
	s.WriteString(titleStyle.Render(titlePrefix + terminalText(m.detailSnippet.Title) + favorite))
	s.WriteString("\n")

	// Show metadata in a compact format
	var metadata []string

	isNote := m.detailSnippet.Kind == models.KindNote
	if isNote {
		format := "Plain text"
		if m.detailSnippet.Language == "markdown" {
			format = "Markdown"
		}
		metadata = append(metadata, languageStyle.Render(format))
	} else if m.detailSnippet.Language != "" {
		metadata = append(metadata, languageStyle.Render("Language: "+terminalText(m.detailSnippet.Language)))
	}

	if len(m.detailSnippet.Tags) > 0 {
		var tagStrs []string
		for _, tag := range m.detailSnippet.Tags {
			tagStrs = append(tagStrs, tagStyle.Render(terminalText(tag.Name)))
		}
		metadata = append(metadata, "Tags: "+strings.Join(tagStrs, " "))
	}

	if m.detailSnippet.IsPublic {
		metadata = append(metadata, dimmedStyle.Render("Public"))
	} else if m.mode == ViewNoteConflict {
		metadata = append(metadata, dimmedStyle.Render("Private"))
	}

	if len(metadata) > 0 {
		s.WriteString(dimmedStyle.Render(strings.Join(metadata, " • ")))
		s.WriteString("\n")
	}

	if m.detailSnippet.Description != "" {
		s.WriteString("\n")
		s.WriteString(dimmedStyle.Render(terminalText(m.detailSnippet.Description)))
		s.WriteString("\n")
	}

	s.WriteString("\n")

	// Multi-file snippet support
	var currentFilename string

	if !isNote && len(m.detailSnippet.Files) > 0 {
		// Multi-file snippet - show file tabs with clear separator
		for i, file := range m.detailSnippet.Files {
			fileStyle := dimmedStyle
			if i == m.selectedFileIdx {
				fileStyle = selectedItemStyle.Underline(true)
			}
			s.WriteString(fileStyle.Render(fmt.Sprintf(" %s ", terminalText(file.Filename))))
			s.WriteString(" ")
		}
		s.WriteString("\n")
		s.WriteString(dimmedStyle.Render(strings.Repeat("─", 60)))
		s.WriteString("\n\n")

		if m.selectedFileIdx >= 0 && m.selectedFileIdx < len(m.detailSnippet.Files) {
			currentFilename = m.detailSnippet.Files[m.selectedFileIdx].Filename
		}
	}

	contentLines, maxContentWidth := m.detailLines()
	availableHeight := m.detailHeight()
	maxLineWidth := max(40, min(calculateMaxLineWidth(contentLines), maxContentWidth))
	if isNote {
		maxLineWidth = maxContentWidth
	}

	// Ensure scroll position is within bounds
	maxScroll := len(contentLines) - availableHeight
	if maxScroll < 0 {
		maxScroll = 0
	}
	if m.detailScroll > maxScroll {
		m.detailScroll = maxScroll
	}

	// Get visible content window
	startLine := m.detailScroll
	endLine := m.detailScroll + availableHeight
	if endLine > len(contentLines) {
		endLine = len(contentLines)
	}

	// Pad all visible lines to max width for consistent rendering
	visibleLines := contentLines[startLine:endLine]
	paddedLines := padLinesToWidth(visibleLines, maxLineWidth)
	visibleContent := strings.Join(paddedLines, "\n")

	s.WriteString(codeBlockStyle.Render(visibleContent))

	// Show scroll indicator if content is larger than viewport
	if len(contentLines) > availableHeight {
		scrollInfo := fmt.Sprintf(" [%d-%d/%d lines]", startLine+1, endLine, len(contentLines))
		if currentFilename != "" {
			scrollInfo = fmt.Sprintf(" %s %s", terminalText(currentFilename), scrollInfo)
		}
		s.WriteString("\n")
		s.WriteString(dimmedStyle.Render(scrollInfo))
	}

	s.WriteString("\n\n")

	helpText := "↑/k up • ↓/j down • esc back • e edit • c copy • q quit"
	if m.mode == ViewNoteConflict {
		helpText = "up/down scroll \u2022 enter use reviewed revision \u2022 esc return to draft"
	} else if m.notePreview {
		helpText = "↑/k up • ↓/j down • F2/esc back to writing • ctrl+s save"
		if m.noteConflict != nil {
			helpText = strings.Replace(helpText, "ctrl+s save", "ctrl+s review latest", 1)
		}
	} else if !isNote && len(m.detailSnippet.Files) > 1 {
		helpText = "←/h prev file • →/l next file • " + helpText
	}
	s.WriteString(helpStyle.Width(m.width).Render(renderHelpText(helpText)))

	return s.String()
}

func (m Model) viewCreateForm() string {
	var s strings.Builder

	if m.templates.draft != nil {
		s.WriteString(m.viewTemplateDraftHeader())
	} else {
		s.WriteString(headerStyle.Render("New " + m.formItem()))
		s.WriteString("\n\n")
	}

	formContent := strings.Builder{}
	for i, input := range m.inputs {
		formContent.WriteString(input.View())
		formContent.WriteString("\n")

		// Render colored tag preview directly below the Tags input field
		if i == 2 {
			tagsStr := strings.TrimSpace(input.Value())
			if tagsStr != "" {
				parsedTags := strings.Split(tagsStr, ",")
				previewStr := strings.Builder{}
				previewStr.WriteString("  Preview: ")
				for _, pt := range parsedTags {
					pt = strings.TrimSpace(pt)
					if pt == "" {
						continue
					}
					exists := false
					for _, existingTag := range m.tags {
						if strings.EqualFold(existingTag.Name, pt) {
							exists = true
							break
						}
					}
					if exists {
						previewStr.WriteString(tagStyle.Render(pt))
					} else {
						previewStr.WriteString(newTagStyle.Render(pt))
					}
					previewStr.WriteString(" ")
				}
				formContent.WriteString(previewStr.String())
				formContent.WriteString("\n")
			}
		}
	}

	if m.err != nil {
		formContent.WriteString(errorStyle.Width(m.width - 10).Render(terminalText(fmt.Sprintf("Error: %s", m.err))))
		formContent.WriteString("\n")
	}

	formContent.WriteString(m.textarea.View())
	formContent.WriteString("\n\n")
	formContent.WriteString(m.formHelp())

	s.WriteString(borderStyle.Render(formContent.String()))
	return s.String()
}

func (m Model) viewEditForm() string {
	var s strings.Builder

	s.WriteString(headerStyle.Render("Edit " + m.formItem()))
	s.WriteString("\n\n")

	formContent := strings.Builder{}
	for i, input := range m.inputs {
		formContent.WriteString(input.View())
		formContent.WriteString("\n")

		// Render colored tag preview directly below the Tags input field
		if i == 2 {
			tagsStr := strings.TrimSpace(input.Value())
			if tagsStr != "" {
				parsedTags := strings.Split(tagsStr, ",")
				previewStr := strings.Builder{}
				previewStr.WriteString("  Preview: ")
				for _, pt := range parsedTags {
					pt = strings.TrimSpace(pt)
					if pt == "" {
						continue
					}
					exists := false
					for _, existingTag := range m.tags {
						if strings.EqualFold(existingTag.Name, pt) {
							exists = true
							break
						}
					}
					if exists {
						previewStr.WriteString(tagStyle.Render(pt))
					} else {
						previewStr.WriteString(newTagStyle.Render(pt))
					}
					previewStr.WriteString(" ")
				}
				formContent.WriteString(previewStr.String())
				formContent.WriteString("\n")
			}
		}
	}

	if m.err != nil {
		formContent.WriteString(errorStyle.Width(m.width - 10).Render(terminalText(fmt.Sprintf("Error: %s", m.err))))
		formContent.WriteString("\n")
	}

	formContent.WriteString(m.textarea.View())
	formContent.WriteString("\n\n")
	if m.noteSaving {
		formContent.WriteString(dimmedStyle.Render("Saving note..."))
		formContent.WriteString("\n")
	}
	formContent.WriteString(m.formHelp())

	s.WriteString(borderStyle.Render(formContent.String()))
	return s.String()
}

func (m Model) viewSearchForm() string {
	var s strings.Builder

	s.WriteString(headerStyle.Render("Search Snippets"))
	s.WriteString("\n\n")

	s.WriteString(m.inputs[0].View())
	s.WriteString("\n\n")

	s.WriteString(helpStyle.Width(m.width).Render(renderHelpText("enter search • esc cancel")))

	return s.String()
}

func (m Model) viewSettings() string {
	var s strings.Builder

	s.WriteString(titleStyle.Render("⚙️  Snippy Settings"))
	s.WriteString("\n\n")

	s.WriteString(dimmedStyle.Render("Configure your Snipo server connection"))
	s.WriteString("\n\n")

	// Server URL field
	s.WriteString(normalItemStyle.Render("Server URL"))
	s.WriteString("\n")
	s.WriteString(dimmedStyle.Render("The URL of your Snipo server (e.g., http://localhost:8081)"))
	s.WriteString("\n")
	s.WriteString(m.inputs[0].View())
	s.WriteString("\n\n")

	// API Key field
	s.WriteString(normalItemStyle.Render("API Key"))
	s.WriteString("\n")
	s.WriteString(dimmedStyle.Render("Your personal API key for authentication"))
	s.WriteString("\n")
	s.WriteString(m.inputs[1].View())
	s.WriteString("\n\n")

	// Current connection status
	s.WriteString(dimmedStyle.Render("─────────────────────────────────────────────────────────"))
	s.WriteString("\n")
	s.WriteString(dimmedStyle.Render("Current connection: "))
	s.WriteString(successStyle.Render(terminalText(m.config.ServerURL)))
	s.WriteString("\n")
	s.WriteString(dimmedStyle.Render("API Key: "))
	if m.config.APIKey != "" {
		s.WriteString(successStyle.Render("••••••••••••••••"))
	} else {
		s.WriteString(errorStyle.Render("Not set"))
	}
	s.WriteString("\n")
	s.WriteString(dimmedStyle.Render("─────────────────────────────────────────────────────────"))

	s.WriteString("\n\n")
	s.WriteString(helpStyle.Width(m.width - 4).Render(renderHelpText("tab/shift+tab navigate • ctrl+s save • esc cancel")))

	return s.String()
}

func (m Model) viewHelp() string {
	var s strings.Builder

	s.WriteString(headerStyle.Render("Snippy - Help"))
	s.WriteString("\n\n")

	help := []struct {
		key  string
		desc string
	}{
		{"↑/k", "Move up in list"},
		{"↓/j", "Move down in list"},
		{"←/h", "Previous page / Previous file (in detail view)"},
		{"→/l", "Next page / Next file (in detail view)"},
		{"enter", "View selected item"},
		{"N", "Start a note from any library"},
		{"F2", "Switch between writing and Markdown preview"},
		{"/", "Search the current library"},
		{"s", "Settings (change server/API key)"},
		{"r", "Refresh list"},
		{"c", "Copy content to clipboard (in detail view)"},
		{"esc", "Go back / Cancel"},
		{"?", "Toggle this help screen"},
		{"q", "Quit application"},
	}

	for _, h := range help {
		fmt.Fprintf(&s, "  %s  %s\n",
			selectedItemStyle.Render(h.key),
			normalItemStyle.Render(h.desc))
	}

	s.WriteString("\n")
	s.WriteString(helpStyle.Width(m.width).Render(renderHelpText("? close help")))

	return s.String()
}

func (m Model) libraryLabel() string {
	switch m.libraryKind {
	case models.KindNote:
		return "Notes"
	case models.KindSnippet:
		return "Snippets"
	default:
		return "All items"
	}
}

func (m Model) formItem() string {
	if m.noteForm {
		return itemLabel(models.KindNote)
	}
	return itemLabel(models.KindSnippet)
}

func itemLabel(kind string) string {
	if kind == models.KindNote {
		return "note"
	}
	return "snippet"
}

func (m Model) formLanguages() []string {
	if m.noteForm {
		return []string{"markdown", "plaintext"}
	}
	return m.allowedLanguages
}

func (m *Model) initNoteFields() {
	m.inputs = m.inputs[:3]
	m.inputs[0].Placeholder = "Note title"
	m.inputs[1].Prompt = "Format:      "
	m.inputs[1].Placeholder = "Markdown or plain text"
	m.inputs[1].SetSuggestions(m.formLanguages())
	m.textarea.Placeholder = "Start writing…"
	m.textarea.SetPromptFunc(0, func(int) string { return "" })
}

func (m Model) formHelp() string {
	text := "tab next field • ctrl+e open external editor • ctrl+s save • esc cancel"
	if m.noteConflict != nil {
		text = strings.Replace(text, "ctrl+s save", "ctrl+s review latest", 1)
	}
	if m.noteForm && strings.EqualFold(strings.TrimSpace(m.inputs[1].Value()), "markdown") {
		text = "F2 preview • " + text
	}
	return helpStyle.Width(m.width - 8).Render(renderHelpText(text))
}

func (m Model) noteDraftPreview() Model {
	title := strings.TrimSpace(m.inputs[0].Value())
	if title == "" {
		title = "Untitled note"
	}
	m.detailSnippet = &api.Snippet{Kind: models.KindNote, Title: title, Language: "markdown", Content: m.textarea.Value()}
	return m
}
