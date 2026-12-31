package api

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/MohamedElashri/snipo/internal/auth"
	"github.com/MohamedElashri/snipo/internal/config"
	"github.com/MohamedElashri/snipo/internal/testutil"
)

func TestS3DeleteRoutesPreserveObjectKey(t *testing.T) {
	const bucket = "snipo-backup-fixture"
	deleted := make(chan string, 2)
	s3 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodHead:
			w.WriteHeader(http.StatusOK)
		case http.MethodDelete:
			deleted <- r.URL.Path
			w.WriteHeader(http.StatusNoContent)
		default:
			t.Errorf("unexpected S3 request: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusMethodNotAllowed)
		}
	}))
	defer s3.Close()

	db := testutil.TestDB(t)
	logger := testutil.TestLogger()
	owner := auth.NewService(db, "fixture-password", "fixture-secret", time.Hour, logger, false)
	session, err := owner.CreateSession()
	if err != nil {
		t.Fatal(err)
	}
	router := NewRouter(RouterConfig{
		DB: db, Logger: logger, AuthService: owner,
		Config: &config.Config{
			Auth:     config.AuthConfig{SessionSecret: "fixture-secret", EncryptionSalt: "fixture-salt"},
			API:      config.APIConfig{RateLimitAdmin: 100},
			Features: config.FeatureFlags{BackupRestore: true},
		},
		S3Config: &config.S3Config{
			Enabled: true, Endpoint: strings.TrimPrefix(s3.URL, "http://"),
			AccessKeyID: "fixture", SecretAccessKey: "fixture", Bucket: bucket, Region: "us-east-1",
		},
	})

	const route = "/api/v1/backup/s3/delete"
	const key = "backups/nested/backup +.zip.enc"
	for _, tc := range []struct {
		name   string
		target string
		status int
	}{
		{"query", route + "?key=" + url.QueryEscape(key), http.StatusOK},
		{"path", route + "/backups/nested/" + url.PathEscape("backup +.zip.enc"), http.StatusOK},
		{"missing", route, http.StatusBadRequest},
		{"traversal_query", route + "?key=" + url.QueryEscape("backups/../secret.json"), http.StatusBadRequest},
		{"outside_prefix_query", route + "?key=" + url.QueryEscape("other/secret.json"), http.StatusBadRequest},
		{"backslash_query", route + "?key=" + url.QueryEscape(`backups\secret.json`), http.StatusBadRequest},
		{"leading_slash_query", route + "?key=" + url.QueryEscape("/backups/secret.json"), http.StatusBadRequest},
	} {
		t.Run(tc.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodDelete, tc.target, nil)
			req.AddCookie(&http.Cookie{Name: "snipo_session", Value: session})
			res := httptest.NewRecorder()
			router.ServeHTTP(res, req)
			if res.Code != tc.status {
				t.Fatalf("got status %d, want %d: %s", res.Code, tc.status, res.Body)
			}
			select {
			case got := <-deleted:
				if want := "/" + bucket + "/" + key; tc.status != http.StatusOK || got != want {
					t.Fatalf("unexpected S3 delete %q", got)
				}
			default:
				if tc.status == http.StatusOK {
					t.Fatal("S3 did not receive a delete request")
				}
			}
		})
	}
}
