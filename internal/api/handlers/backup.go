package handlers

import (
	"errors"
	"io"
	"log/slog"
	"net/http"

	"github.com/MohamedElashri/snipo/internal/utils"

	"github.com/MohamedElashri/snipo/internal/services"
	"github.com/MohamedElashri/snipo/pkg/models"
)

// BackupHandler handles backup-related HTTP requests
type BackupHandler struct {
	backupSvc *services.BackupService
	s3SyncSvc *services.S3SyncService // May be nil if S3 is not configured
}

// NewBackupHandler creates a new backup handler
func NewBackupHandler(backupSvc *services.BackupService, s3SyncSvc *services.S3SyncService) *BackupHandler {
	return &BackupHandler{
		backupSvc: backupSvc,
		s3SyncSvc: s3SyncSvc,
	}
}

// Export handles GET /api/v1/backup/export
// GET query params: format (json|zip) only
// POST JSON body: { "format": "json|zip", "password": "optional" }
func (h *BackupHandler) Export(w http.ResponseWriter, r *http.Request) {
	opts := models.ExportOptions{
		Format: r.URL.Query().Get("format"),
	}

	// Reject passwords in URL query parameters because they can appear in server logs.
	if r.URL.Query().Get("password") != "" {
		Error(w, r, http.StatusBadRequest, "PASSWORD_IN_URL", "Use POST /api/v1/backup/export to encrypt backups with a password")
		return
	}

	if r.Method == http.MethodPost && r.Body != nil {
		if err := DecodeJSON(r, &opts); err != nil && err != io.EOF {
			Error(w, r, http.StatusBadRequest, "INVALID_JSON", "Invalid request body")
			return
		}
	}

	if opts.Format == "" {
		opts.Format = "json"
	}

	content, filename, err := h.backupSvc.Export(r.Context(), opts)
	if err != nil {
		Error(w, r, http.StatusInternalServerError, "BACKUP_FAILED", err.Error())
		return
	}

	// Determine content type
	contentType := "application/json"
	if opts.Format == "zip" {
		contentType = "application/zip"
	}
	if opts.Password != "" {
		contentType = "application/octet-stream"
	}

	w.Header().Set("Content-Type", contentType)
	w.Header().Set("Content-Disposition", "attachment; filename=\""+filename+"\"")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(content)
}

// Import handles POST /api/v1/backup/import
// Form data: file (multipart), strategy (replace|merge|skip), password (optional)
func (h *BackupHandler) Import(w http.ResponseWriter, r *http.Request) {
	// Bound the entire request, allowing a small multipart envelope around the file.
	const maxRequestSize = services.MaxBackupSize + (1 << 20)
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestSize)
	if err := r.ParseMultipartForm(1 << 20); err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			Error(w, r, http.StatusRequestEntityTooLarge, "BACKUP_TOO_LARGE", services.ErrBackupTooLarge.Error())
			return
		}
		Error(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Failed to parse form data")
		return
	}

	defer func() {
		if err := r.MultipartForm.RemoveAll(); err != nil {
			slog.Error("failed to remove temporary backup upload", "error", err)
		}
	}()
	file, header, err := r.FormFile("file")
	if err != nil {
		Error(w, r, http.StatusBadRequest, "MISSING_FILE", "No backup file provided")
		return
	}
	defer func() {
		if err := file.Close(); err != nil {
			slog.Error("failed to close file", "error", err)
		}
	}()

	if header.Size > services.MaxBackupSize {
		Error(w, r, http.StatusRequestEntityTooLarge, "BACKUP_TOO_LARGE", services.ErrBackupTooLarge.Error())
		return
	}
	content, err := io.ReadAll(io.LimitReader(file, services.MaxBackupSize+1))
	if err != nil {
		Error(w, r, http.StatusBadRequest, "READ_ERROR", "Failed to read backup file")
		return
	}

	opts := models.ImportOptions{
		Strategy: r.FormValue("strategy"),
		Password: r.FormValue("password"),
	}

	if opts.Strategy == "" {
		opts.Strategy = "merge"
	}

	result, err := h.backupSvc.Import(r.Context(), content, opts)
	if err != nil {
		if errors.Is(err, services.ErrBackupTooLarge) {
			Error(w, r, http.StatusRequestEntityTooLarge, "BACKUP_TOO_LARGE", err.Error())
			return
		}
		if errors.Is(err, services.ErrDecryptionFailed) {
			Error(w, r, http.StatusBadRequest, "DECRYPTION_FAILED", "Failed to decrypt backup - wrong password?")
			return
		}
		if errors.Is(err, services.ErrInvalidBackupFormat) {
			Error(w, r, http.StatusBadRequest, "INVALID_FORMAT", "Invalid backup file format")
			return
		}
		Error(w, r, http.StatusInternalServerError, "IMPORT_FAILED", err.Error())
		return
	}

	OK(w, r, result)
}

// S3Sync handles POST /api/v1/backup/s3/sync
// Body: { "format": "json|zip", "password": "optional" }
func (h *BackupHandler) S3Sync(w http.ResponseWriter, r *http.Request) {
	if h.s3SyncSvc == nil {
		Error(w, r, http.StatusServiceUnavailable, "S3_NOT_CONFIGURED", "S3 storage is not configured")
		return
	}

	var opts models.ExportOptions
	if err := DecodeJSON(r, &opts); err != nil {
		// Use defaults if no body
		opts.Format = "json"
	}

	result, err := h.s3SyncSvc.SyncToS3(r.Context(), opts)
	if err != nil {
		Error(w, r, http.StatusInternalServerError, "SYNC_FAILED", err.Error())
		return
	}

	OK(w, r, result)
}

// S3List handles GET /api/v1/backup/s3/list
func (h *BackupHandler) S3List(w http.ResponseWriter, r *http.Request) {
	if h.s3SyncSvc == nil {
		Error(w, r, http.StatusServiceUnavailable, "S3_NOT_CONFIGURED", "S3 storage is not configured")
		return
	}

	backups, err := h.s3SyncSvc.ListBackups(r.Context())
	if err != nil {
		Error(w, r, http.StatusInternalServerError, "LIST_FAILED", err.Error())
		return
	}

	OK(w, r, backups)
}

// S3Restore handles POST /api/v1/backup/s3/restore
// Body: { "key": "backups/snipo-backup-xxx.json", "strategy": "replace|merge|skip", "password": "optional" }
func (h *BackupHandler) S3Restore(w http.ResponseWriter, r *http.Request) {
	if h.s3SyncSvc == nil {
		Error(w, r, http.StatusServiceUnavailable, "S3_NOT_CONFIGURED", "S3 storage is not configured")
		return
	}

	var req struct {
		Key      string `json:"key"`
		Strategy string `json:"strategy"`
		Password string `json:"password"`
	}

	if err := DecodeJSON(r, &req); err != nil {
		Error(w, r, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return
	}

	if req.Key == "" {
		Error(w, r, http.StatusBadRequest, "MISSING_KEY", "Backup key is required")
		return
	}
	if err := services.ValidateS3BackupKey(req.Key); err != nil {
		Error(w, r, http.StatusBadRequest, "INVALID_KEY", "Backup key must be under backups/")
		return
	}

	opts := models.ImportOptions{
		Strategy: req.Strategy,
		Password: req.Password,
	}

	if opts.Strategy == "" {
		opts.Strategy = "merge"
	}

	result, err := h.s3SyncSvc.RestoreFromS3(r.Context(), req.Key, opts)
	if err != nil {
		if errors.Is(err, services.ErrInvalidBackupKey) {
			Error(w, r, http.StatusBadRequest, "INVALID_KEY", "Backup key must be under backups/")
			return
		}
		if errors.Is(err, services.ErrBackupTooLarge) {
			Error(w, r, http.StatusRequestEntityTooLarge, "BACKUP_TOO_LARGE", err.Error())
			return
		}
		if errors.Is(err, services.ErrInvalidBackupFormat) {
			Error(w, r, http.StatusBadRequest, "INVALID_FORMAT", "Invalid backup file format")
			return
		}
		if errors.Is(err, services.ErrDecryptionFailed) {
			Error(w, r, http.StatusBadRequest, "DECRYPTION_FAILED", "Failed to decrypt backup - wrong password?")
			return
		}
		Error(w, r, http.StatusInternalServerError, "RESTORE_FAILED", err.Error())
		return
	}

	OK(w, r, result)
}

// S3Delete accepts the backup key in the query or trailing path.
func (h *BackupHandler) S3Delete(w http.ResponseWriter, r *http.Request) {
	if h.s3SyncSvc == nil {
		Error(w, r, http.StatusServiceUnavailable, "S3_NOT_CONFIGURED", "S3 storage is not configured")
		return
	}

	key := utils.URLParam(r, "*")
	if key == "" {
		key = r.URL.Query().Get("key")
	}
	if key == "" {
		Error(w, r, http.StatusBadRequest, "MISSING_KEY", "Backup key is required")
		return
	}
	if err := services.ValidateS3BackupKey(key); err != nil {
		Error(w, r, http.StatusBadRequest, "INVALID_KEY", "Backup key must be under backups/")
		return
	}

	if err := h.s3SyncSvc.DeleteBackup(r.Context(), key); err != nil {
		if errors.Is(err, services.ErrInvalidBackupKey) {
			Error(w, r, http.StatusBadRequest, "INVALID_KEY", "Backup key must be under backups/")
			return
		}
		Error(w, r, http.StatusInternalServerError, "DELETE_FAILED", err.Error())
		return
	}

	OK(w, r, map[string]string{
		"message": "Backup deleted successfully",
	})
}

// S3Status handles GET /api/v1/backup/s3/status
func (h *BackupHandler) S3Status(w http.ResponseWriter, r *http.Request) {
	status := map[string]interface{}{
		"enabled": h.s3SyncSvc != nil,
	}

	OK(w, r, status)
}
