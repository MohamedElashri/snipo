package services

import (
	"context"
	"errors"
	"testing"

	"github.com/MohamedElashri/snipo/pkg/models"
)

func TestValidateS3BackupKey(t *testing.T) {
	valid := []string{
		"backups/snipo-backup-2026.json",
		"backups/nested/backup +.zip.enc",
		"backups/a.zip",
	}
	for _, key := range valid {
		if err := ValidateS3BackupKey(key); err != nil {
			t.Errorf("ValidateS3BackupKey(%q) returned error: %v", key, err)
		}
	}

	invalid := []string{
		"",
		"/",
		"/backups/snipo-backup.json",
		"backups",
		"backups/",
		"backups/.",
		"backups/..",
		"backups/../secret.json",
		"backups/nested/../../secret.json",
		"../backups/snipo-backup.json",
		"backups\\secret.json",
		"backups/nested\\..\\secret.json",
		"other/snipo-backup.json",
		"backups2/snipo-backup.json",
		"backups/snipo\x00.json",
	}
	for _, key := range invalid {
		if err := ValidateS3BackupKey(key); !errors.Is(err, ErrInvalidBackupKey) {
			t.Errorf("ValidateS3BackupKey(%q) = %v, want ErrInvalidBackupKey", key, err)
		}
	}
}

func TestS3SyncServiceRejectsInvalidKeysBeforeStorageAccess(t *testing.T) {
	svc := NewS3SyncService(nil, nil, nil)
	ctx := context.Background()
	for _, key := range []string{"", "/backups/a.json", "backups/../secret", "backups\\a.json", "other/a.json"} {
		if _, err := svc.RestoreFromS3(ctx, key, models.ImportOptions{}); !errors.Is(err, ErrInvalidBackupKey) {
			t.Errorf("RestoreFromS3(%q) = %v, want ErrInvalidBackupKey", key, err)
		}
		if err := svc.DeleteBackup(ctx, key); !errors.Is(err, ErrInvalidBackupKey) {
			t.Errorf("DeleteBackup(%q) = %v, want ErrInvalidBackupKey", key, err)
		}
	}
}
