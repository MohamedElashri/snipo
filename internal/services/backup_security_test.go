package services

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/MohamedElashri/snipo/internal/repository"
	"github.com/MohamedElashri/snipo/internal/testutil"
	"github.com/MohamedElashri/snipo/pkg/models"
)

func TestImportRejectsOversizedBackups(t *testing.T) {
	const limit = 50 << 20
	svc := &BackupService{}
	raw := bytes.Repeat([]byte(" "), limit+1)
	for _, zipped := range []bool{false, true} {
		content := raw
		if zipped {
			var archive bytes.Buffer
			zw := zip.NewWriter(&archive)
			metadata, err := zw.Create("metadata.json")
			if err != nil {
				t.Fatal(err)
			}
			if _, err := metadata.Write(raw); err != nil {
				t.Fatal(err)
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			content = archive.Bytes()
		}
		_, err := svc.Import(context.Background(), content, models.ImportOptions{})
		if err == nil || !strings.Contains(err.Error(), "size limit") {
			t.Errorf("zipped=%v: expected size limit error, got %v", zipped, err)
		}
	}
}

func TestBoundedImportPreservesNormalBackups(t *testing.T) {
	for _, format := range []string{"json", "zip"} {
		for _, password := range []string{"", "fixture-password"} {
			t.Run(format+"/"+map[bool]string{false: "plain", true: "encrypted"}[password != ""], func(t *testing.T) {
				db := testutil.TestDB(t)
				logger := testutil.TestLogger()
				tags := repository.NewTagRepository(db)
				folders := repository.NewFolderRepository(db)
				files := repository.NewSnippetFileRepository(db)
				snippets := NewSnippetService(repository.NewSnippetRepository(db), logger).WithTagRepo(tags).WithFolderRepo(folders).WithFileRepo(files)
				svc := NewBackupService(db, snippets, tags, folders, files, logger, "fixture-salt")
				ctx := context.Background()
				_, err := snippets.Create(ctx, &models.SnippetInput{Title: "Original", Language: "plaintext", Files: []models.SnippetFileInput{{Filename: "example.txt", Content: "private backup marker", Language: "plaintext"}}})
				if err != nil {
					t.Fatal(err)
				}
				content, _, err := svc.Export(ctx, models.ExportOptions{Format: format, Password: password})
				if err != nil {
					t.Fatal(err)
				}
				result, err := svc.Import(ctx, content, models.ImportOptions{Strategy: "replace", Password: password})
				if err != nil {
					t.Fatal(err)
				}
				if result.SnippetsImported != 1 || len(result.Errors) != 0 {
					t.Fatalf("import: %+v", result)
				}
				list, err := snippets.List(ctx, models.SnippetFilter{Limit: 10})
				if err != nil || len(list.Data) != 1 {
					t.Fatalf("restored snippets: %+v, %v", list, err)
				}
				restored, err := snippets.GetByID(ctx, list.Data[0].ID)
				if err != nil || len(restored.Files) != 1 || restored.Files[0].Content != "private backup marker" {
					t.Fatalf("restored content: %+v, %v", restored, err)
				}
			})
		}
	}
}

func backupFixture(t *testing.T) (*BackupService, *SnippetService) {
	t.Helper()
	db := testutil.TestDB(t)
	logger := testutil.TestLogger()
	tags := repository.NewTagRepository(db)
	folders := repository.NewFolderRepository(db)
	files := repository.NewSnippetFileRepository(db)
	snippets := NewSnippetService(repository.NewSnippetRepository(db), logger).WithTagRepo(tags).WithFolderRepo(folders).WithFileRepo(files)
	return NewBackupService(db, snippets, tags, folders, files, logger, "fixture-salt"), snippets
}

func TestInvalidReplacementBackupPreservesExistingData(t *testing.T) {
	for _, content := range []string{`null`, `{}`, `{"version":"1.0"}`, `{"version":"unexpected"}`, `{"version":"1.0","snippets":[{"title":"Invalid","content":""}]}`} {
		svc, snippets := backupFixture(t)
		ctx := context.Background()
		original, err := snippets.Create(ctx, &models.SnippetInput{Title: "Keep me", Content: "Original code", Language: "plaintext"})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Import(ctx, []byte(content), models.ImportOptions{Strategy: "replace"}); err == nil {
			t.Errorf("invalid replacement accepted: %s", content)
		}
		if _, err := snippets.GetByID(ctx, original.ID); err != nil {
			t.Errorf("invalid replacement deleted original data: %s: %v", content, err)
		}
	}
}

func TestReplacementBackupRollsBackOnWriteFailure(t *testing.T) {
	for _, tt := range []struct {
		name    string
		trigger string
	}{
		{
			name: "clearing old data",
			trigger: `CREATE TRIGGER fail_replace BEFORE DELETE ON tags
				BEGIN SELECT RAISE(ABORT, 'fixture write failure'); END`,
		},
		{
			name: "restoring a file after clearing old data",
			trigger: `CREATE TRIGGER fail_replace BEFORE INSERT ON snippet_files
				WHEN NEW.filename = 'reject.txt' BEGIN SELECT RAISE(ABORT, 'fixture write failure'); END`,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			svc, snippets := backupFixture(t)
			svc.db.SetMaxOpenConns(1)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			original, err := snippets.Create(ctx, &models.SnippetInput{
				Title: "Original", Tags: []string{"original-tag"},
				Files: []models.SnippetFileInput{{Filename: "keep.txt", Content: "Keep me"}},
			})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := svc.db.ExecContext(ctx, tt.trigger); err != nil {
				t.Fatal(err)
			}
			content := []byte(`{"version":"1.0","tags":[{"id":1,"name":"new-tag"}],"snippets":[
				{"title":"Valid first item","content":"first"},
				{"title":"Item with file","files":[{"filename":"reject.txt","content":"second"}]}]}`)
			result, err := svc.Import(ctx, content, models.ImportOptions{Strategy: "replace"})
			if err == nil || !strings.Contains(err.Error(), "fixture write failure") || result != nil {
				t.Fatalf("replacement result = %+v, %v; want write failure", result, err)
			}
			kept, err := snippets.GetByID(ctx, original.ID)
			if err != nil {
				t.Fatal(err)
			}
			if len(kept.Files) != 1 || kept.Files[0].Content != "Keep me" || len(kept.Tags) != 1 || kept.Tags[0].Name != "original-tag" {
				t.Fatalf("original relationships changed: files = %+v, tags = %+v", kept.Files, kept.Tags)
			}
			listed, err := snippets.List(ctx, models.SnippetFilter{Page: 1, Limit: 10})
			if err != nil || len(listed.Data) != 1 || listed.Data[0].ID != original.ID {
				t.Fatalf("replacement was partially committed: %+v, %v", listed, err)
			}
			tags, err := svc.tagRepo.List(ctx)
			if err != nil || len(tags) != 1 || tags[0].Name != "original-tag" {
				t.Fatalf("replacement tags were partially committed: %+v, %v", tags, err)
			}
		})
	}
}

func TestReplacementBackupKeepsFilesFromAnInstanceWithAHigherLimit(t *testing.T) {
	svc, snippets := backupFixture(t)
	snippets.WithMaxFiles(1)
	ctx := context.Background()
	content := []byte(`{"version":"1.0","snippets":[{"title":"Two files","files":[
		{"filename":"first.txt","content":"first"},{"filename":"second.txt","content":"second"}]}]}`)
	if result, err := svc.Import(ctx, content, models.ImportOptions{Strategy: "replace"}); err != nil || result.SnippetsImported != 1 {
		t.Fatalf("replacement result = %+v, %v", result, err)
	}
	listed, err := snippets.List(ctx, models.SnippetFilter{Page: 1, Limit: 10})
	if err != nil || len(listed.Data) != 1 || len(listed.Data[0].Files) != 2 || listed.Data[0].Files[1].Content != "second" {
		t.Fatalf("replacement dropped files: %+v, %v", listed, err)
	}
	snippet := listed.Data[0]
	input := backupSnippetInput(snippet)
	for i, file := range snippet.Files {
		input.Files[i].ID = file.ID
	}
	input.Files[1].Content = "edited second file"
	updated, err := snippets.Update(ctx, snippet.ID, input)
	if err != nil || len(updated.Files) != 2 || updated.Files[0].Content != "first" || updated.Files[1].Content != "edited second file" {
		t.Fatalf("edit after replacement = %+v, %v", updated, err)
	}
}

func TestZipWithoutMetadataCannotReplaceData(t *testing.T) {
	for _, withFile := range []bool{false, true} {
		t.Run(fmt.Sprintf("with-file=%t", withFile), func(t *testing.T) {
			svc, snippets := backupFixture(t)
			ctx := context.Background()
			original, err := snippets.Create(ctx, &models.SnippetInput{Title: "Keep me", Content: "Original code", Language: "plaintext"})
			if err != nil {
				t.Fatal(err)
			}
			var archive bytes.Buffer
			zw := zip.NewWriter(&archive)
			if withFile {
				file, err := zw.Create("unrelated.txt")
				if err != nil {
					t.Fatal(err)
				}
				if _, err := file.Write([]byte("This is not a Snipo backup")); err != nil {
					t.Fatal(err)
				}
			}
			if err := zw.Close(); err != nil {
				t.Fatal(err)
			}
			if _, err := svc.Import(ctx, archive.Bytes(), models.ImportOptions{Strategy: "replace"}); !errors.Is(err, ErrInvalidBackupFormat) {
				t.Errorf("ZIP without metadata must be rejected: %v", err)
			}
			if _, err := snippets.GetByID(ctx, original.ID); err != nil {
				t.Errorf("ZIP without metadata deleted existing data: %v", err)
			}
		})
	}
}

func TestBackupExportIncludesEveryPage(t *testing.T) {
	svc, snippets := backupFixture(t)
	ctx := context.Background()
	for i := 0; i < 101; i++ {
		if _, err := snippets.Create(ctx, &models.SnippetInput{Title: fmt.Sprintf("Snippet %03d", i), Content: "code", Language: "plaintext"}); err != nil {
			t.Fatal(err)
		}
	}
	archived, err := snippets.Create(ctx, &models.SnippetInput{Title: "Archived", Content: "Archived code", Language: "plaintext", IsArchived: true})
	if err != nil {
		t.Fatal(err)
	}
	content, _, err := svc.Export(ctx, models.ExportOptions{Format: "json"})
	if err != nil {
		t.Fatal(err)
	}
	var backup models.BackupData
	if err := json.Unmarshal(content, &backup); err != nil {
		t.Fatal(err)
	}
	if len(backup.Snippets) != 102 {
		t.Fatalf("backup silently omitted snippets: got %d, want 102 including archived", len(backup.Snippets))
	}
	foundArchived := false
	for _, snippet := range backup.Snippets {
		if snippet.ID == archived.ID && snippet.IsArchived {
			foundArchived = true
		}
	}
	if !foundArchived {
		t.Fatal("archived snippet was omitted")
	}
	merged, err := svc.Import(ctx, content, models.ImportOptions{Strategy: "merge"})
	if err != nil || merged.SnippetsImported != 0 {
		t.Fatalf("merge missed existing snippets beyond the first page: %+v %v", merged, err)
	}
}

func TestGenuineEmptyBackupCanReplaceData(t *testing.T) {
	svc, snippets := backupFixture(t)
	ctx := context.Background()
	content, _, err := svc.Export(ctx, models.ExportOptions{Format: "json"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := snippets.Create(ctx, &models.SnippetInput{Title: "Temporary", Content: "code", Language: "plaintext"}); err != nil {
		t.Fatal(err)
	}
	result, err := svc.Import(ctx, content, models.ImportOptions{Strategy: "replace"})
	if err != nil || result.SnippetsImported != 0 {
		t.Fatalf("genuine empty backup rejected: %+v %v", result, err)
	}
	remaining, err := svc.listBackupSnippets(ctx)
	if err != nil || len(remaining) != 0 {
		t.Fatalf("empty replacement failed: %d %v", len(remaining), err)
	}
}

func TestExportFailsRatherThanReturningIncompleteMetadata(t *testing.T) {
	for _, table := range []string{"tags", "folders"} {
		svc, _ := backupFixture(t)
		if _, err := svc.db.Exec("DROP TABLE " + table); err != nil {
			t.Fatal(err)
		}
		content, filename, err := svc.Export(context.Background(), models.ExportOptions{Format: "json"})
		if err == nil || content != nil || filename != "" {
			t.Fatalf("failed %s lookup produced a partial backup: filename=%q err=%v", table, filename, err)
		}
	}
}

func TestBackupRestorePreservesNestedFoldersAndExpiration(t *testing.T) {
	svc, snippets := backupFixture(t)
	ctx := t.Context()
	expires := time.Now().UTC().Add(time.Hour).Truncate(time.Second)
	parentA, parentB := int64(10), int64(20)
	content, err := json.Marshal(models.BackupData{
		Version: BackupVersion,
		Folders: []models.Folder{
			{ID: 30, Name: "Shared", ParentID: &parentA},
			{ID: 40, Name: "Shared", ParentID: &parentB},
			{ID: parentA, Name: "Operations"},
			{ID: parentB, Name: "Development"},
		},
		Snippets: []models.Snippet{
			{Title: "Runbook", Content: "Start here", Language: "plaintext", ExpiresAt: &expires, Folders: []models.Folder{{ID: 30}}},
			{Title: "Scratch", Content: "Working notes", Language: "plaintext", Folders: []models.Folder{{ID: 40}}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	result, err := svc.Import(ctx, content, models.ImportOptions{Strategy: "replace"})
	if err != nil || result.FoldersImported != 4 || result.SnippetsImported != 2 || len(result.Errors) != 0 {
		t.Fatalf("restore = %+v, %v", result, err)
	}
	list, err := snippets.List(ctx, models.DefaultSnippetFilter())
	if err != nil || len(list.Data) != 2 {
		t.Fatalf("restored snippets = %+v, %v", list, err)
	}
	for _, summary := range list.Data {
		snippet, err := snippets.GetByID(ctx, summary.ID)
		if err != nil || len(snippet.Folders) != 1 || snippet.Folders[0].Name != "Shared" || snippet.Folders[0].ParentID == nil {
			t.Fatalf("restored snippet lost its nested folder: %+v, %v", snippet, err)
		}
		parent, err := svc.folderRepo.GetByID(ctx, *snippet.Folders[0].ParentID)
		if err != nil {
			t.Fatal(err)
		}
		wantParent := "Development"
		if snippet.Title == "Runbook" {
			wantParent = "Operations"
			if snippet.ExpiresAt == nil || !snippet.ExpiresAt.Equal(expires) {
				t.Fatalf("expiration = %v, want %v", snippet.ExpiresAt, expires)
			}
		}
		if parent.Name != wantParent {
			t.Fatalf("%s parent = %s, want %s", snippet.Title, parent.Name, wantParent)
		}
	}
}

func TestZipExportSanitizesPathTraversalFilenames(t *testing.T) {
	svc := &BackupService{}
	data := models.BackupData{
		Version: BackupVersion,
		Snippets: []models.Snippet{
			{
				ID:       "id-1",
				Title:    "../../outside",
				Language: "plaintext",
				Files: []models.SnippetFile{
					{Filename: "../../etc/evil.txt", Content: "x"},
					{Filename: "..", Content: "y"},
				},
			},
		},
	}
	raw, err := svc.createZipBackup(data)
	if err != nil {
		t.Fatal(err)
	}
	zr, err := zip.NewReader(bytes.NewReader(raw), int64(len(raw)))
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range zr.File {
		if strings.Contains(f.Name, "..") || strings.Contains(f.Name, "\\") || strings.HasPrefix(f.Name, "/") {
			t.Fatalf("unsafe ZIP entry name: %q", f.Name)
		}
	}
}

func TestValidateRejectsTraversalFilenames(t *testing.T) {
	svc, _ := backupFixture(t)
	bad := []string{"../evil.txt", "sub/file.txt", `sub\file.txt`, "..", "."}
	for _, name := range bad {
		content, err := json.Marshal(models.BackupData{
			Version: BackupVersion,
			Snippets: []models.Snippet{
				{Title: "S", Language: "plaintext", Files: []models.SnippetFile{{Filename: name, Content: "x"}}},
			},
		})
		if err != nil {
			t.Fatal(err)
		}
		if _, err := svc.Import(context.Background(), content, models.ImportOptions{Strategy: "replace"}); err == nil {
			t.Fatalf("expected filename %q to be rejected on replacement import", name)
		}
	}
}

func TestBackupEncryptionV2AndLegacyDecrypt(t *testing.T) {
	svc := &BackupService{encryptionSalt: "legacy-salt"}
	plaintext := []byte(`{"version":"1.0","snippets":[]}`)
	password := "strong-backup-password"

	ct1, err := svc.encrypt(plaintext, password)
	if err != nil {
		t.Fatalf("encrypt #1 failed: %v", err)
	}
	ct2, err := svc.encrypt(plaintext, password)
	if err != nil {
		t.Fatalf("encrypt #2 failed: %v", err)
	}

	if !bytes.HasPrefix(ct1, []byte(backupEncMagicV2)) || !bytes.HasPrefix(ct2, []byte(backupEncMagicV2)) {
		t.Fatal("expected v2 magic header on encrypted backups")
	}
	salt1 := ct1[len(backupEncMagicV2) : len(backupEncMagicV2)+backupEncSaltLen]
	salt2 := ct2[len(backupEncMagicV2) : len(backupEncMagicV2)+backupEncSaltLen]
	if bytes.Equal(salt1, salt2) {
		t.Fatal("expected distinct random salts for identical plaintext and password")
	}
	if bytes.Equal(ct1, ct2) {
		t.Fatal("expected distinct ciphertexts for identical plaintext and password")
	}

	// Decrypt works even when configured encryptionSalt changes.
	otherSaltSvc := &BackupService{encryptionSalt: "completely-different-salt"}
	got, err := otherSaltSvc.decrypt(ct1, password)
	if err != nil {
		t.Fatalf("v2 decrypt with different configured salt failed: %v", err)
	}
	if !bytes.Equal(got, plaintext) {
		t.Fatalf("decrypted plaintext = %q, want %q", got, plaintext)
	}

	// Wrong password fails.
	if _, err := svc.decrypt(ct1, "wrong-password"); err == nil {
		t.Fatal("expected decryption with wrong password to fail")
	}

	// Tampered header fails AAD verification.
	tampered := append([]byte(nil), ct1...)
	tampered[len(backupEncMagicV2)] ^= 0x01
	if _, err := svc.decrypt(tampered, password); err == nil {
		t.Fatal("expected decryption with tampered salt header to fail")
	}

	// Truncated v2 payload fails cleanly.
	if _, err := svc.decrypt([]byte(backupEncMagicV2+"short"), password); err == nil {
		t.Fatal("expected decryption of truncated v2 payload to fail")
	}

	// Legacy v1 backup encrypted with configured salt + 100k iterations still decrypts.
	legacyKey := svc.deriveKey(password)
	block, err := aes.NewCipher(legacyKey)
	if err != nil {
		t.Fatal(err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		t.Fatal(err)
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		t.Fatal(err)
	}
	legacyCT := gcm.Seal(nonce, nonce, plaintext, nil)

	legacyGot, err := svc.decrypt(legacyCT, password)
	if err != nil {
		t.Fatalf("legacy decrypt failed: %v", err)
	}
	if !bytes.Equal(legacyGot, plaintext) {
		t.Fatalf("legacy decrypted plaintext = %q, want %q", legacyGot, plaintext)
	}
}
