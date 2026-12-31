package services

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/MohamedElashri/snipo/internal/repository"
	"github.com/MohamedElashri/snipo/internal/validation"
	"github.com/MohamedElashri/snipo/pkg/models"
	"golang.org/x/crypto/pbkdf2"
)

const (
	BackupVersion = "1.0"
	// MaxBackupSize bounds uploaded and decoded backup data, including ZIP metadata.
	MaxBackupSize = 50 << 20
)

var (
	ErrBackupTooLarge      = errors.New("backup exceeds the 50 MiB size limit")
	ErrInvalidBackupFormat = errors.New("invalid backup format")
	ErrDecryptionFailed    = errors.New("decryption failed - wrong password?")
)

// BackupService handles backup and restore operations
type BackupService struct {
	db             *sql.DB
	snippetSvc     *SnippetService
	tagRepo        *repository.TagRepository
	folderRepo     *repository.FolderRepository
	fileRepo       *repository.SnippetFileRepository
	templateRepo   *repository.TemplateRepository
	logger         *slog.Logger
	encryptionSalt string
}

// NewBackupService creates a new backup service
func NewBackupService(
	db *sql.DB,
	snippetSvc *SnippetService,
	tagRepo *repository.TagRepository,
	folderRepo *repository.FolderRepository,
	fileRepo *repository.SnippetFileRepository,
	logger *slog.Logger,
	encryptionSalt string,
) *BackupService {
	return &BackupService{
		db:             db,
		snippetSvc:     snippetSvc,
		tagRepo:        tagRepo,
		folderRepo:     folderRepo,
		fileRepo:       fileRepo,
		logger:         logger,
		encryptionSalt: encryptionSalt,
	}
}

func (b *BackupService) WithTemplateRepo(repo *repository.TemplateRepository) *BackupService {
	b.templateRepo = repo
	return b
}

// Export creates a complete backup of all data
func (b *BackupService) Export(ctx context.Context, opts models.ExportOptions) ([]byte, string, error) {
	data := models.BackupData{
		Version:   BackupVersion,
		CreatedAt: time.Now().UTC(),
	}

	// Paginate explicitly; the ordinary list API caps each page at 100 items.
	snippets, err := b.listBackupSnippets(ctx)
	if err != nil {
		return nil, "", fmt.Errorf("failed to get snippets: %w", err)
	}
	data.Snippets = snippets

	if b.templateRepo != nil {
		templates, err := b.templateRepo.Snapshots(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("export templates: %w", err)
		}
		data.Templates = &templates
		origins, err := b.templateRepo.SnippetOrigins(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("export snippet origins: %w", err)
		}
		for i := range data.Snippets {
			if origin, ok := origins[data.Snippets[i].ID]; ok {
				data.Snippets[i].TemplateOrigin = &origin
			}
		}
	}

	// Gather all tags
	if b.tagRepo != nil {
		tags, err := b.tagRepo.List(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("failed to get tags: %w", err)
		} else {
			data.Tags = tags
		}
	}

	// Gather all folders
	if b.folderRepo != nil {
		folders, err := b.folderRepo.List(ctx)
		if err != nil {
			return nil, "", fmt.Errorf("failed to get folders: %w", err)
		} else {
			data.Folders = folders
		}
	}

	var content []byte
	var filename string

	if opts.Format == "zip" {
		content, err = b.createZipBackup(data)
		if err != nil {
			return nil, "", fmt.Errorf("failed to create zip backup: %w", err)
		}
		filename = fmt.Sprintf("snipo-backup-%s.zip", time.Now().Format("2006-01-02-150405"))
	} else {
		// Default to JSON
		content, err = json.MarshalIndent(data, "", "  ")
		if err != nil {
			return nil, "", fmt.Errorf("failed to marshal backup: %w", err)
		}
		filename = fmt.Sprintf("snipo-backup-%s.json", time.Now().Format("2006-01-02-150405"))
	}

	// Encrypt if password provided
	if opts.Password != "" {
		content, err = b.encrypt(content, opts.Password)
		if err != nil {
			return nil, "", fmt.Errorf("failed to encrypt backup: %w", err)
		}
		filename = filename + ".enc"
	}

	b.logger.Info("backup exported",
		"snippets", len(data.Snippets),
		"tags", len(data.Tags),
		"folders", len(data.Folders),
	)

	return content, filename, nil
}

// listBackupSnippets includes archived items and every page, while preserving
// the existing exclusion of Trash. List already loads files and relationships.
func (b *BackupService) listBackupSnippets(ctx context.Context) ([]models.Snippet, error) {
	var snippets []models.Snippet
	for _, archived := range []bool{false, true} {
		for page := 1; ; page++ {
			response, err := b.snippetSvc.List(ctx, models.SnippetFilter{Page: page, Limit: 100,
				SortBy: "id", SortOrder: "asc", IsArchived: &archived})
			if err != nil {
				return nil, err
			}
			snippets = append(snippets, response.Data...)
			if page >= response.Pagination.TotalPages {
				break
			}
		}
	}
	return snippets, nil
}

type backupItemKey struct {
	kind, title, language, content string
	folderID                       int64
}

func backupKey(snippet models.Snippet, folderID int64) backupItemKey {
	if snippet.Kind == models.KindNote {
		return backupItemKey{kind: models.KindNote, title: snippet.Title, language: snippet.Language,
			content: snippet.Content, folderID: folderID}
	}
	return backupItemKey{kind: models.KindSnippet, title: snippet.Title}
}

func backupSnippetInput(snippet models.Snippet) *models.SnippetInput {
	input := &models.SnippetInput{Kind: snippet.Kind, Title: snippet.Title, Description: snippet.Description,
		Content: snippet.Content, Language: snippet.Language, IsPublic: snippet.IsPublic,
		IsArchived: snippet.IsArchived, ExpiresAt: snippet.ExpiresAt, TemplateOrigin: snippet.TemplateOrigin}
	for _, tag := range snippet.Tags {
		input.Tags = append(input.Tags, tag.Name)
	}
	for _, file := range snippet.Files {
		input.Files = append(input.Files, models.SnippetFileInput{Filename: file.Filename, Content: file.Content, Language: file.Language})
	}
	return input
}

// Check a replacement before clearing anything. Merge/skip retain partial-import
// behavior, where invalid individual records are reported without deleting data.
func validateReplacementBackup(data models.BackupData) error {
	for i, tag := range data.Tags {
		if errs := validation.ValidateTagInput(tag.Name); errs.HasErrors() {
			return fmt.Errorf("%w: tag %d: %s", ErrInvalidBackupFormat, i+1, errs)
		}
	}
	for i, folder := range data.Folders {
		if errs := validation.ValidateFolderInput(folder.Name); errs.HasErrors() {
			return fmt.Errorf("%w: folder %d: %s", ErrInvalidBackupFormat, i+1, errs)
		}
	}
	for i, snippet := range data.Snippets {
		if err := validateTemplateOrigin(snippet.TemplateOrigin); err != nil {
			return fmt.Errorf("%w: snippet %d: %v", ErrInvalidBackupFormat, i+1, err)
		}
		if errs := validation.ValidateItemInput(backupSnippetInput(snippet)); errs.HasErrors() {
			return fmt.Errorf("%w: snippet %d: %s", ErrInvalidBackupFormat, i+1, errs)
		}
	}
	return nil
}

// A matching version alone is not a backup: require its snippets collection.
// An explicit null/empty collection remains valid for genuine empty exports.
func decodeBackupMetadata(content []byte, data *models.BackupData) error {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(content, &fields); err != nil || fields["snippets"] == nil {
		return ErrInvalidBackupFormat
	}
	if err := json.Unmarshal(content, data); err != nil || data.Version != BackupVersion {
		return ErrInvalidBackupFormat
	}
	return nil
}

// Import restores data from a backup
func (b *BackupService) Import(ctx context.Context, content []byte, opts models.ImportOptions) (*models.ImportResult, error) {
	if len(content) > MaxBackupSize {
		return nil, ErrBackupTooLarge
	}
	// Decrypt if password provided
	var err error
	if opts.Password != "" {
		content, err = b.decrypt(content, opts.Password)
		if err != nil {
			return nil, ErrDecryptionFailed
		}
	}

	var data models.BackupData

	// Try JSON first
	if err := decodeBackupMetadata(content, &data); err != nil {
		// Try ZIP
		zr, zipErr := zip.NewReader(bytes.NewReader(content), int64(len(content)))
		if zipErr != nil {
			return nil, ErrInvalidBackupFormat
		}

		metadataFound := false
		for _, f := range zr.File {
			if f.Name == "metadata.json" {
				if f.UncompressedSize64 > MaxBackupSize {
					return nil, ErrBackupTooLarge
				}
				rc, err := f.Open()
				if err != nil {
					return nil, fmt.Errorf("failed to open metadata: %w", err)
				}
				metadata, readErr := io.ReadAll(io.LimitReader(rc, MaxBackupSize+1))
				_ = rc.Close()
				if len(metadata) > MaxBackupSize {
					return nil, ErrBackupTooLarge
				}
				if readErr != nil {
					return nil, fmt.Errorf("failed to read metadata: %w", readErr)
				}
				if err := decodeBackupMetadata(metadata, &data); err != nil {
					return nil, fmt.Errorf("failed to decode metadata: %w", err)
				}
				metadataFound = true
				break
			}
		}
		if !metadataFound {
			return nil, ErrInvalidBackupFormat
		}
	}

	if data.Templates != nil {
		if err := validateTemplateSnapshots(*data.Templates); err != nil {
			return nil, fmt.Errorf("%w: %v", ErrInvalidBackupFormat, err)
		}
	}

	var result *models.ImportResult
	if opts.Strategy == "replace" {
		if err := validateReplacementBackup(data); err != nil {
			return nil, err
		}
		result, err = b.replace(ctx, data)
	} else {
		result, err = b.importData(ctx, data, opts.Strategy, nil)
	}
	if err != nil {
		return nil, err
	}
	b.logger.Info("backup imported",
		"snippets", result.SnippetsImported,
		"tags", result.TagsImported,
		"folders", result.FoldersImported,
		"errors", len(result.Errors),
	)
	return result, nil
}

func (b *BackupService) replace(ctx context.Context, data models.BackupData) (*models.ImportResult, error) {
	tx, err := b.db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("begin backup replacement: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	// Bind a private copy of the services to the same transaction. Concurrent
	// requests continue to use their existing repositories on the pool.
	restore := *b
	restore.tagRepo = repository.NewTagRepository(tx)
	restore.folderRepo = repository.NewFolderRepository(tx)
	if b.templateRepo != nil {
		restore.templateRepo = repository.NewTemplateRepository(tx)
	}
	snippets := *b.snippetSvc
	snippets.repo = repository.NewSnippetRepository(tx)
	snippets.strictRestore = true
	if snippets.tagRepo != nil {
		snippets.tagRepo = restore.tagRepo
	}
	if snippets.folderRepo != nil {
		snippets.folderRepo = restore.folderRepo
	}
	if snippets.fileRepo != nil {
		snippets.fileRepo = repository.NewSnippetFileRepository(tx)
	}
	if snippets.historyRepo != nil {
		snippets.historyRepo = repository.NewHistoryRepository(tx)
	}
	if snippets.settingsRepo != nil {
		snippets.settingsRepo = repository.NewSettingsRepository(tx)
	}
	restore.snippetSvc = &snippets

	result, err := restore.importData(ctx, data, "replace", tx)
	if err != nil {
		return nil, err
	}
	if len(result.Errors) != 0 {
		return nil, fmt.Errorf("backup replacement failed (%d restore errors): %s", len(result.Errors), result.Errors[0])
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("commit backup replacement: %w", err)
	}
	return result, nil
}

func (b *BackupService) importData(ctx context.Context, data models.BackupData, strategy string, tx *sql.Tx) (*models.ImportResult, error) {
	result := &models.ImportResult{}

	var previousFolders []models.Folder
	if tx != nil && data.Templates == nil && b.templateRepo != nil {
		var err error
		previousFolders, err = b.folderRepo.List(ctx)
		if err != nil {
			return nil, fmt.Errorf("read existing template destinations: %w", err)
		}
	}

	// Handle strategy
	if tx != nil {
		if err := clearAllData(ctx, tx); err != nil {
			return nil, fmt.Errorf("failed to clear existing data: %w", err)
		}
	}

	// Build lookup maps for existing data to avoid duplicates
	existingTags, err := b.tagRepo.List(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list existing tags: %w", err)
	}
	existingTagsByName := make(map[string]*models.Tag)
	for i := range existingTags {
		existingTagsByName[existingTags[i].Name] = &existingTags[i]
	}

	existingSnippets, err := b.listBackupSnippets(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list existing snippets: %w", err)
	}
	existingItems := make(map[backupItemKey]string)
	for _, snippet := range existingSnippets {
		var folderID int64
		if len(snippet.Folders) > 0 {
			folderID = snippet.Folders[0].ID
		}
		existingItems[backupKey(snippet, folderID)] = snippet.ID
	}

	// Import tags first (needed for relationships)
	tagMap := make(map[int64]int64) // old ID -> new ID
	for _, tag := range data.Tags {
		oldID := tag.ID
		// Check if tag already exists by name
		if existingTag, exists := existingTagsByName[tag.Name]; exists {
			tagMap[oldID] = existingTag.ID
			// Don't count as imported since it already existed
		} else {
			// Create new tag
			newTag, err := b.tagRepo.Create(ctx, &models.TagInput{
				Name:  tag.Name,
				Color: tag.Color,
			})
			if err == nil {
				tagMap[oldID] = newTag.ID
				existingTagsByName[tag.Name] = newTag // Add to map to prevent duplicates
				result.TagsImported++
			} else {
				result.Errors = append(result.Errors, fmt.Sprintf("tag %s: %v", validation.TruncateForLog(tag.Name, 50), err))
			}
		}
	}

	folderMap, err := b.importFolders(ctx, data.Folders, result)
	if err != nil {
		return nil, err
	}

	if data.Templates != nil && b.templateRepo != nil {
		for i := range *data.Templates {
			item := &(*data.Templates)[i]
			for j := range item.Revisions {
				def := &item.Revisions[j].Definition
				if def.FolderID != nil {
					id, mapped := folderMap[*def.FolderID]
					def.FolderID = nil
					if mapped {
						def.FolderID = &id
					}
				}
			}
		}
		count, err := b.templateRepo.RestoreSnapshots(ctx, *data.Templates, tx != nil)
		if err != nil {
			return nil, fmt.Errorf("restore templates: %w", err)
		}
		result.TemplatesImported = count
	}

	if len(previousFolders) != 0 {
		restoredFolders, err := b.folderRepo.List(ctx)
		if err != nil {
			return nil, fmt.Errorf("read restored template destinations: %w", err)
		}
		if err := b.templateRepo.RemapFolders(ctx, matchFolderDestinations(previousFolders, restoredFolders)); err != nil {
			return nil, fmt.Errorf("restore existing template destinations: %w", err)
		}
	}

	snippetMap := make(map[string]string)
	for _, snippet := range data.Snippets {
		input := backupSnippetInput(snippet)
		var folderID int64
		if len(snippet.Folders) > 0 {
			if mappedID, ok := folderMap[snippet.Folders[0].ID]; ok {
				folderID = mappedID
				input.FolderID = &folderID
			}
		}
		key := backupKey(snippet, folderID)
		if existingID, exists := existingItems[key]; exists && (strategy == "skip" || strategy == "merge") {
			snippetMap[snippet.ID] = existingID
			continue
		}

		var created *models.Snippet
		var err error
		if input.TemplateOrigin != nil {
			created, err = b.snippetSvc.createFromTemplate(ctx, input, false)
		} else {
			created, err = b.snippetSvc.Create(ctx, input)
		}
		if err == nil {
			snippetMap[snippet.ID] = created.ID
			result.SnippetsImported++
			// Add to map to prevent duplicates within same import
			existingItems[key] = created.ID
		} else {
			result.Errors = append(result.Errors, fmt.Sprintf("snippet %s: %v", validation.TruncateForLog(snippet.Title, 100), err))
		}
	}

	for _, folder := range data.Folders {
		if folder.OverviewSnippetID == nil {
			continue
		}
		folderID, hasFolder := folderMap[folder.ID]
		snippetID, hasSnippet := snippetMap[*folder.OverviewSnippetID]
		if !hasFolder || !hasSnippet {
			continue
		}
		restored, err := b.folderRepo.GetByID(ctx, folderID)
		if err == nil && restored.OverviewSnippetID == nil {
			err = b.folderRepo.SetOverview(ctx, folderID, &snippetID)
		}
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("folder overview %s: %v", validation.TruncateForLog(folder.Name, 100), err))
		}
	}

	return result, nil
}

// A pre-template backup replaces the folder tree but preserves the current
// templates. Match their previous destinations by the full folder path.
func matchFolderDestinations(previous, restored []models.Folder) map[int64]int64 {
	type location struct {
		parent int64
		name   string
	}
	destination := make(map[location]int64, len(restored))
	for _, folder := range restored {
		parent := int64(0)
		if folder.ParentID != nil {
			parent = *folder.ParentID
		}
		destination[location{parent, folder.Name}] = folder.ID
	}
	original := make(map[int64]models.Folder, len(previous))
	for _, folder := range previous {
		original[folder.ID] = folder
	}

	mapped := make(map[int64]int64, len(previous))
	var resolve func(int64) int64
	resolve = func(id int64) int64 {
		if result, known := mapped[id]; known {
			return result
		}
		folder, found := original[id]
		if !found {
			return 0
		}
		mapped[id] = 0
		parent := int64(0)
		if folder.ParentID != nil {
			parent = resolve(*folder.ParentID)
			if parent == 0 {
				return 0
			}
		}
		mapped[id] = destination[location{parent, folder.Name}]
		return mapped[id]
	}
	for _, folder := range previous {
		resolve(folder.ID)
	}
	return mapped
}

// importFolders uses the restored parent and name together to match folders.
func (b *BackupService) importFolders(ctx context.Context, folders []models.Folder, result *models.ImportResult) (map[int64]int64, error) {
	type location struct {
		parent int64
		name   string
	}
	existing, err := b.folderRepo.List(ctx)
	if err != nil {
		return nil, err
	}
	byLocation := make(map[location][]int64, len(existing))
	for _, folder := range existing {
		key := location{name: folder.Name}
		if folder.ParentID != nil {
			key.parent = *folder.ParentID
		}
		byLocation[key] = append(byLocation[key], folder.ID)
	}

	sourceIDs := make(map[int64]bool, len(folders))
	for _, folder := range folders {
		sourceIDs[folder.ID] = true
	}
	children := make(map[int64][]models.Folder)
	var queue []models.Folder
	for _, folder := range folders {
		if folder.ParentID != nil && sourceIDs[*folder.ParentID] {
			children[*folder.ParentID] = append(children[*folder.ParentID], folder)
		} else {
			queue = append(queue, folder)
		}
	}

	folderMap := make(map[int64]int64, len(folders))
	visited := make(map[int64]bool, len(folders))
	for i := 0; i < len(queue); i++ {
		folder := queue[i]
		if visited[folder.ID] {
			continue
		}
		visited[folder.ID] = true
		queue = append(queue, children[folder.ID]...)
		key := location{name: folder.Name}
		input := &models.FolderInput{Name: folder.Name, Icon: folder.Icon, SortOrder: folder.SortOrder}
		if folder.ParentID != nil {
			parentID, ok := folderMap[*folder.ParentID]
			if !ok {
				result.Errors = append(result.Errors, fmt.Sprintf("folder %s: parent was not imported", validation.TruncateForLog(folder.Name, 100)))
				continue
			}
			key.parent = parentID
			input.ParentID = &parentID
		}
		if matches := byLocation[key]; len(matches) > 0 {
			folderMap[folder.ID] = matches[0]
			byLocation[key] = matches[1:]
			continue
		}
		created, err := b.folderRepo.Create(ctx, input)
		if err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("folder %s: %v", validation.TruncateForLog(folder.Name, 100), err))
			continue
		}
		folderMap[folder.ID] = created.ID
		result.FoldersImported++
	}
	if len(visited) < len(sourceIDs) {
		result.Errors = append(result.Errors, "Some folder parents form a cycle")
	}
	return folderMap, nil
}

// createZipBackup creates a ZIP archive with snippets as individual files
func (b *BackupService) createZipBackup(data models.BackupData) ([]byte, error) {
	buf := new(bytes.Buffer)
	zw := zip.NewWriter(buf)

	// Add snippets as individual files
	for _, s := range data.Snippets {
		if s.Kind == models.KindNote {
			filename := fmt.Sprintf("notes/%s-%s.%s", sanitizeFilename(s.Title), sanitizeFilename(s.ID), getExtension(s.Language))
			w, err := zw.Create(filename)
			if err != nil {
				return nil, err
			}
			if _, err := w.Write([]byte(s.Content)); err != nil {
				return nil, err
			}
		} else if len(s.Files) > 0 {
			for _, f := range s.Files {
				filename := fmt.Sprintf("snippets/%s/%s", sanitizeFilename(s.Title), sanitizeFilename(f.Filename))
				w, err := zw.Create(filename)
				if err != nil {
					return nil, err
				}
				if _, err := w.Write([]byte(f.Content)); err != nil {
					return nil, err
				}
			}
		} else {
			// Legacy single-file snippet
			ext := getExtension(s.Language)
			filename := fmt.Sprintf("snippets/%s.%s", sanitizeFilename(s.Title), ext)
			w, err := zw.Create(filename)
			if err != nil {
				return nil, err
			}
			if _, err := w.Write([]byte(s.Content)); err != nil {
				return nil, err
			}
		}
	}

	// Add metadata
	metaW, err := zw.Create("metadata.json")
	if err != nil {
		return nil, err
	}
	if err := json.NewEncoder(metaW).Encode(data); err != nil {
		return nil, err
	}

	if err := zw.Close(); err != nil {
		return nil, err
	}

	return buf.Bytes(), nil
}

// clearAllData removes all snippets, tags, and folders
func clearAllData(ctx context.Context, tx *sql.Tx) error {
	queries := []string{
		"DELETE FROM snippet_template_origins",
		"DELETE FROM note_capture_requests",
		"DELETE FROM snippet_tags",
		"DELETE FROM snippet_folders",
		"DELETE FROM snippet_files",
		"DELETE FROM snippets",
		"DELETE FROM tags",
		"DELETE FROM folders",
	}

	for _, q := range queries {
		if _, err := tx.ExecContext(ctx, q); err != nil {
			return fmt.Errorf("%s: %w", q, err)
		}
	}

	return nil
}

// sanitizeFilename removes path traversal and invalid characters from a ZIP path segment.
func sanitizeFilename(name string) string {
	result := strings.TrimSpace(name)
	// Replace invalid characters and path separators.
	invalid := []string{"/", "\\", ":", "*", "?", "\"", "<", ">", "|", ".."}
	for _, c := range invalid {
		result = strings.ReplaceAll(result, c, "_")
	}
	result = strings.Trim(result, ". ")
	if result == "" {
		result = "item"
	}
	// Limit length
	if len(result) > 50 {
		result = result[:50]
	}
	return result
}

// getExtension returns file extension for a language
func getExtension(lang string) string {
	extensions := map[string]string{
		"javascript": "js",
		"typescript": "ts",
		"python":     "py",
		"go":         "go",
		"rust":       "rs",
		"java":       "java",
		"c":          "c",
		"cpp":        "cpp",
		"csharp":     "cs",
		"php":        "php",
		"ruby":       "rb",
		"swift":      "swift",
		"kotlin":     "kt",
		"scala":      "scala",
		"html":       "html",
		"css":        "css",
		"scss":       "scss",
		"json":       "json",
		"yaml":       "yaml",
		"xml":        "xml",
		"markdown":   "md",
		"sql":        "sql",
		"bash":       "sh",
		"shell":      "sh",
		"powershell": "ps1",
		"dockerfile": "dockerfile",
		"nginx":      "conf",
		"toml":       "toml",
		"ini":        "ini",
		"makefile":   "mk",
	}

	if ext, ok := extensions[lang]; ok {
		return ext
	}
	return "txt"
}

const (
	backupEncMagicV2      = "SNIPOENC2"
	backupEncSaltLen      = 32
	backupEncIterationsV2 = 600000
	backupEncIterationsV1 = 100000
)

// deriveKey derives a legacy 32-byte key from password using the configured salt.
func (b *BackupService) deriveKey(password string) []byte {
	return pbkdf2.Key([]byte(password), []byte(b.encryptionSalt), backupEncIterationsV1, 32, sha256.New)
}

// encrypt encrypts data using AES-256-GCM with a versioned header and per-backup random salt.
func (b *BackupService) encrypt(data []byte, password string) ([]byte, error) {
	salt := make([]byte, backupEncSaltLen)
	if _, err := rand.Read(salt); err != nil {
		return nil, err
	}

	key := pbkdf2.Key([]byte(password), salt, backupEncIterationsV2, 32, sha256.New)

	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}

	if len(data) > MaxBackupSize {
		return nil, ErrBackupTooLarge
	}
	header := make([]byte, 0, len(backupEncMagicV2)+backupEncSaltLen)
	header = append(header, backupEncMagicV2...)
	header = append(header, salt...)

	// Bound pre-allocation by MaxBackupSize to avoid integer overflow on Seal buffer sizing.
	out := make([]byte, 0, len(header)+len(nonce)+len(data)+gcm.Overhead())
	out = append(out, header...)
	out = append(out, nonce...)
	return gcm.Seal(out, nonce, data, header), nil
}

// decrypt decrypts v2 (per-backup salt) and legacy v1 (configured salt) AES-256-GCM backups.
func (b *BackupService) decrypt(data []byte, password string) ([]byte, error) {
	if bytes.HasPrefix(data, []byte(backupEncMagicV2)) {
		headerLen := len(backupEncMagicV2) + backupEncSaltLen
		if len(data) < headerLen {
			return nil, errors.New("ciphertext too short")
		}
		header := data[:headerLen]
		salt := data[len(backupEncMagicV2):headerLen]
		payload := data[headerLen:]
		key := pbkdf2.Key([]byte(password), salt, backupEncIterationsV2, 32, sha256.New)
		return decryptWithKey(payload, key, header)
	}
	return decryptWithKey(data, b.deriveKey(password), nil)
}

// decryptWithKey performs the actual AES-256-GCM decryption with a given key and optional AAD.
func decryptWithKey(data []byte, key []byte, aad []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}

	nonceSize := gcm.NonceSize()
	if len(data) < nonceSize {
		return nil, errors.New("ciphertext too short")
	}

	nonce, ciphertext := data[:nonceSize], data[nonceSize:]
	return gcm.Open(nil, nonce, ciphertext, aad)
}

// Unused but kept for reference
var _ = filepath.Base
