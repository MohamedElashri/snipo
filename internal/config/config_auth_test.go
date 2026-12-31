package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAuthDisabled(t *testing.T) {
	tests := []struct {
		name              string
		envVars           map[string]string
		expectError       bool
		expectAuthEnabled bool
		expectDisabled    bool
	}{
		{
			name: "Default behavior - auth enabled with password",
			envVars: map[string]string{
				"SNIPO_MASTER_PASSWORD": "test123",
			},
			expectError:       false,
			expectAuthEnabled: true,
			expectDisabled:    false,
		},
		{
			name: "Auth disabled - no password required",
			envVars: map[string]string{
				"SNIPO_DISABLE_AUTH": "true",
			},
			expectError:       false,
			expectAuthEnabled: false,
			expectDisabled:    true,
		},
		{
			name: "Auth disabled - password ignored",
			envVars: map[string]string{
				"SNIPO_DISABLE_AUTH":    "true",
				"SNIPO_MASTER_PASSWORD": "test123",
			},
			expectError:       false,
			expectAuthEnabled: false,
			expectDisabled:    true,
		},
		{
			name: "Auth enabled without password - should error",
			envVars: map[string]string{
				"SNIPO_DISABLE_AUTH": "false",
			},
			expectError:       true,
			expectAuthEnabled: true,
			expectDisabled:    false,
		},
		{
			name: "Auth disabled with hash - hash ignored",
			envVars: map[string]string{
				"SNIPO_DISABLE_AUTH":         "true",
				"SNIPO_MASTER_PASSWORD_HASH": "$argon2id$salt$hash",
			},
			expectError:       false,
			expectAuthEnabled: false,
			expectDisabled:    true,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			// Clear all relevant env vars
			_ = os.Unsetenv("SNIPO_MASTER_PASSWORD")
			_ = os.Unsetenv("SNIPO_MASTER_PASSWORD_HASH")
			_ = os.Unsetenv("SNIPO_DISABLE_AUTH")
			_ = os.Unsetenv("SNIPO_SESSION_SECRET")

			// Set test env vars
			for k, v := range tt.envVars {
				_ = os.Setenv(k, v)
			}
			// Always set session secret and encryption salt to avoid auto-generation into /data
			_ = os.Setenv("SNIPO_SESSION_SECRET", "test-session-secret-32chars!!")
			_ = os.Setenv("SNIPO_ENCRYPTION_SALT", "test-encryption-salt-32chars!!")

			cfg, err := Load()

			if tt.expectError {
				if err == nil {
					t.Errorf("Expected error but got none")
				}
				return
			}

			if err != nil {
				t.Errorf("Unexpected error: %v", err)
				return
			}

			if cfg.Auth.Disabled != tt.expectDisabled {
				t.Errorf("Expected Auth.Disabled=%v, got %v", tt.expectDisabled, cfg.Auth.Disabled)
			}

			if tt.expectDisabled {
				// When auth is disabled, password fields should be cleared
				if cfg.Auth.MasterPassword != "" || cfg.Auth.MasterPasswordHash != "" {
					t.Errorf("Expected passwords to be cleared when auth is disabled")
				}
			}
		})
	}

	// Clean up
	_ = os.Unsetenv("SNIPO_MASTER_PASSWORD")
	_ = os.Unsetenv("SNIPO_MASTER_PASSWORD_HASH")
	_ = os.Unsetenv("SNIPO_DISABLE_AUTH")
	_ = os.Unsetenv("SNIPO_SESSION_SECRET")
	_ = os.Unsetenv("SNIPO_ENCRYPTION_SALT")
}

func TestAuthEnabledByDefault(t *testing.T) {
	// Test that without SNIPO_DISABLE_AUTH set, behavior is the same as before

	// Clear env
	_ = os.Unsetenv("SNIPO_MASTER_PASSWORD")
	_ = os.Unsetenv("SNIPO_MASTER_PASSWORD_HASH")
	_ = os.Unsetenv("SNIPO_DISABLE_AUTH")
	_ = os.Unsetenv("SNIPO_SESSION_SECRET")

	// Set minimal config (old way)
	_ = os.Setenv("SNIPO_MASTER_PASSWORD", "test123")
	_ = os.Setenv("SNIPO_SESSION_SECRET", "test-secret-key-123456789012")
	_ = os.Setenv("SNIPO_ENCRYPTION_SALT", "test-encryption-salt-32chars!!")

	cfg, err := Load()
	if err != nil {
		t.Fatalf("expected password requirement when auth is enabled: %v", err)
	}

	if cfg.Auth.Disabled {
		t.Error("auth should be enabled by default")
	}

	if cfg.Auth.MasterPassword == "" {
		t.Error("Master password should be set")
	}

	// Clean up
	_ = os.Unsetenv("SNIPO_MASTER_PASSWORD")
	_ = os.Unsetenv("SNIPO_SESSION_SECRET")
	_ = os.Unsetenv("SNIPO_ENCRYPTION_SALT")
}

func TestSecretPersistenceFailsFast(t *testing.T) {
	setupBaseEnv := func(t *testing.T, dbPath string) {
		t.Helper()
		t.Setenv("SNIPO_DISABLE_AUTH", "true")
		t.Setenv("SNIPO_DB_PATH", dbPath)
		t.Setenv("SNIPO_SESSION_SECRET", "")
		t.Setenv("SNIPO_ENCRYPTION_SALT", "")
	}

	t.Run("session_secret_mkdir_blocked", func(t *testing.T) {
		blockedParent := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(blockedParent, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		setupBaseEnv(t, filepath.Join(blockedParent, "snipo.db"))
		if _, err := Load(); err == nil {
			t.Fatal("expected Load to fail when session secret directory cannot be created")
		}
	})

	t.Run("session_secret_write_blocked", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, ".session_secret"), 0700); err != nil {
			t.Fatal(err)
		}
		setupBaseEnv(t, filepath.Join(dir, "snipo.db"))
		if _, err := Load(); err == nil {
			t.Fatal("expected Load to fail when .session_secret cannot be written")
		}
	})

	t.Run("encryption_salt_mkdir_blocked", func(t *testing.T) {
		blockedParent := filepath.Join(t.TempDir(), "not-a-dir")
		if err := os.WriteFile(blockedParent, []byte("x"), 0600); err != nil {
			t.Fatal(err)
		}
		setupBaseEnv(t, filepath.Join(blockedParent, "snipo.db"))
		t.Setenv("SNIPO_SESSION_SECRET", "preset-secret")
		if _, err := Load(); err == nil {
			t.Fatal("expected Load to fail when encryption salt directory cannot be created")
		}
	})

	t.Run("encryption_salt_write_blocked", func(t *testing.T) {
		dir := t.TempDir()
		if err := os.Mkdir(filepath.Join(dir, ".encryption_salt"), 0700); err != nil {
			t.Fatal(err)
		}
		setupBaseEnv(t, filepath.Join(dir, "snipo.db"))
		t.Setenv("SNIPO_SESSION_SECRET", "preset-secret")
		if _, err := Load(); err == nil {
			t.Fatal("expected Load to fail when .encryption_salt cannot be written")
		}
	})

	t.Run("writable_dir_persists_and_reuses_secrets", func(t *testing.T) {
		dir := t.TempDir()
		setupBaseEnv(t, filepath.Join(dir, "snipo.db"))

		cfg1, err := Load()
		if err != nil {
			t.Fatalf("first Load failed: %v", err)
		}
		if !cfg1.Auth.SessionSecretGenerated || !cfg1.Auth.EncryptionSaltGenerated {
			t.Fatal("expected generated flags to be true on first Load")
		}

		for _, name := range []string{".session_secret", ".encryption_salt"} {
			info, err := os.Stat(filepath.Join(dir, name))
			if err != nil {
				t.Fatalf("expected %s to exist: %v", name, err)
			}
			if perm := info.Mode().Perm(); perm != 0600 {
				t.Fatalf("%s permissions = %o, want 0600", name, perm)
			}
		}

		cfg2, err := Load()
		if err != nil {
			t.Fatalf("second Load failed: %v", err)
		}
		if cfg2.Auth.SessionSecret != cfg1.Auth.SessionSecret {
			t.Fatal("expected persisted session secret to be reused")
		}
		if cfg2.Auth.EncryptionSalt != cfg1.Auth.EncryptionSalt {
			t.Fatal("expected persisted encryption salt to be reused")
		}
	})
}
