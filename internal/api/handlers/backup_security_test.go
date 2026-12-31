package handlers

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/MohamedElashri/snipo/internal/services"
)

type spacesReader struct{}

func (spacesReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = ' '
	}
	return len(p), nil
}

func TestImportUploadLimit(t *testing.T) {
	for _, size := range []int64{(50 << 20) + 1, 52 << 20} {
		// A streaming body without Content-Length proves this is an actual read bound.
		body := io.MultiReader(strings.NewReader("--boundary\r\nContent-Disposition: form-data; name=\"file\"; filename=\"backup.json\"\r\n\r\n"), io.LimitReader(spacesReader{}, size), strings.NewReader("\r\n--boundary--\r\n"))
		req := httptest.NewRequest(http.MethodPost, "/api/v1/backup/import", body)
		req.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
		w := httptest.NewRecorder()
		NewBackupHandler(nil, nil).Import(w, req)
		if w.Code != http.StatusRequestEntityTooLarge {
			t.Errorf("size %d: expected 413, got %d: %s", size, w.Code, w.Body.String())
		}
	}
}

func TestS3RestoreRejectsInvalidBackupKeys(t *testing.T) {
	handler := NewBackupHandler(nil, services.NewS3SyncService(nil, nil, nil))
	for _, body := range []string{
		`{"key":"/backups/a.json"}`,
		`{"key":"backups/../secret.json"}`,
		`{"key":"backups\\secret.json"}`,
		`{"key":"other/a.json"}`,
		`{"key":"backups/"}`,
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/backup/s3/restore", bytes.NewBufferString(body))
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		handler.S3Restore(w, req)
		if w.Code != http.StatusBadRequest {
			t.Errorf("body %s: expected 400, got %d: %s", body, w.Code, w.Body.String())
		}
	}
}
